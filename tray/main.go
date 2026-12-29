package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/getlantern/systray"
)

const createNoWindow = 0x08000000

var (
	mu       sync.Mutex
	wantRun  bool // true while the tray wants the collector running
	child    *exec.Cmd
	exePath  string
	serveArg string
	dataDir  string
	webURL   string
)

func browserURL(serve string) string {
	host, _, err := net.SplitHostPort(serve)
	if err != nil {
		return "http://127.0.0.1:8089/"
	}
	if host == "0.0.0.0" || host == "::" || host == "" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, strings.Split(serve, ":")[1]) + "/"
}

// trayServe reads the listen address from data/settings.json (the web
// settings page edits it); falls back to the -serve flag, then 0.0.0.0:8089.
func trayServe() string {
	if data, err := os.ReadFile(filepath.Join(dataDir, "settings.json")); err == nil {
		var s struct {
			Serve string `json:"serve"`
		}
		if json.Unmarshal(data, &s) == nil && s.Serve != "" {
			return s.Serve
		}
	}
	if serveArg != "" {
		return serveArg
	}
	return "0.0.0.0:8089"
}

func startChild() error {
	mu.Lock()
	defer mu.Unlock()
	wantRun = true
	if child != nil && child.Process != nil {
		return fmt.Errorf("already running (pid %d)", child.Process.Pid)
	}
	args := []string{"-serve", trayServe()}
	if dataDir != "" {
		args = append(args, "-out", dataDir)
	}
	cmd := exec.Command(exePath, args...)
	cmd.Dir = filepath.Dir(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	child = cmd
	go func() {
		_ = cmd.Wait()
		mu.Lock()
		if child == cmd {
			child = nil
		}
		want := wantRun
		mu.Unlock()
		if want {
			// Collector died unexpectedly: restart it instead of leaving
			// a dead service behind. The menu restart path calls
			// stopChild first, which clears wantRun, so no double start.
			time.Sleep(2 * time.Second)
			if err := startChild(); err != nil {
				log.Printf("auto-restart child failed: %v", err)
			}
		}
	}()
	return nil
}

func stopChild() {
	mu.Lock()
	defer mu.Unlock()
	wantRun = false
	if child != nil && child.Process != nil {
		_ = child.Process.Kill()
	}
	child = nil
}

// Login autostart lives in the per-user Run registry key, independent of
// this process. The tray owns the toggle so one menu click enables or
// disables it; the -autostart flag exposes the same switch for testing.
const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "BasaltCost"

func runReg(args ...string) error {
	c := exec.Command("reg.exe", args...)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return c.Run()
}

func autostartEnabled() bool {
	c := exec.Command("reg.exe", "query", runKey, "/v", runValue)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := c.Output()
	return err == nil && bytes.Contains(out, []byte(runValue))
}

func setAutostart(on bool) error {
	if on {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return runReg("add", runKey, "/v", runValue, "/t", "REG_SZ", "/d", "\""+exe+"\"", "/f")
	}
	return runReg("delete", runKey, "/v", runValue, "/f")
}

func openBrowser() {
	// rundll32 url.dll,FileProtocolHandler opens the URL in the default browser.
	c := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", webURL)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	_ = c.Start()
}

// drawIcon renders a 64x64 PNG: dark rounded tile, three rising bars and a bolt.
func drawIcon() []byte {
	const n = 64
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	bg := color.RGBA{13, 26, 38, 255}
	set := func(x, y int, c color.RGBA) {
		if x >= 0 && x < n && y >= 0 && y < n {
			img.Set(x, y, c)
		}
	}
	// rounded tile
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			corner := 14
			dx, dy := 0, 0
			if x < corner {
				dx = corner - x
			}
			if x >= n-corner {
				dx = x - (n - corner - 1)
			}
			if y < corner {
				dy = corner - y
			}
			if y >= n-corner {
				dy = y - (n - corner - 1)
			}
			if dx*dx+dy*dy <= corner*corner {
				set(x, y, bg)
			}
		}
	}
	bar := func(x, w, h int, c color.RGBA) {
		for yy := n - 12 - h; yy < n-12; yy++ {
			for xx := x; xx < x+w; xx++ {
				set(xx, yy, c)
			}
		}
	}
	bar(10, 9, 18, color.RGBA{22, 163, 190, 255})
	bar(22, 9, 30, color.RGBA{45, 212, 191, 255})
	bar(34, 9, 42, color.RGBA{52, 199, 123, 255})
	// bolt: outline along polygon edges
	yellow := color.RGBA{250, 204, 21, 255}
	poly := [][2]int{{48, 8}, {38, 34}, {46, 34}, {42, 56}, {55, 28}, {47, 28}}
	seg := func(a, b [2]int) {
		dx := b[0] - a[0]
		dy := b[1] - a[1]
		steps := len([]int{dx, dy})
		_ = steps
		for t := 0; t <= 24; t++ {
			x := a[0] + dx*t/24
			y := a[1] + dy*t/24
			for _, d := range []int{-1, 0, 1} {
				set(x+d, y, yellow)
				set(x, y+d, yellow)
			}
		}
	}
	for i := 0; i < len(poly); i++ {
		seg(poly[i], poly[(i+1)%len(poly)])
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	// Wrap the PNG in an .ico container: systray loads it with
	// LoadImage(IMAGE_ICON), which needs the ICO format.
	pngData := buf.Bytes()
	ico := new(bytes.Buffer)
	_ = binary.Write(ico, binary.LittleEndian, uint16(0))  // reserved
	_ = binary.Write(ico, binary.LittleEndian, uint16(1))  // type: icon
	_ = binary.Write(ico, binary.LittleEndian, uint16(1))  // count
	_ = binary.Write(ico, binary.LittleEndian, byte(64))   // width
	_ = binary.Write(ico, binary.LittleEndian, byte(64))   // height
	_ = binary.Write(ico, binary.LittleEndian, byte(0))    // palette colors
	_ = binary.Write(ico, binary.LittleEndian, byte(0))    // reserved
	_ = binary.Write(ico, binary.LittleEndian, uint16(1))  // planes
	_ = binary.Write(ico, binary.LittleEndian, uint16(32)) // bit count
	_ = binary.Write(ico, binary.LittleEndian, uint32(len(pngData)))
	_ = binary.Write(ico, binary.LittleEndian, uint32(22)) // offset
	_, _ = ico.Write(pngData)
	return ico.Bytes()
}

var _ = binary.LittleEndian

func onReady() {
	systray.SetIcon(drawIcon())
	systray.SetTooltip("Basalt 成本统计")
	open := systray.AddMenuItem("打开报表", "在浏览器打开报表")
	systray.AddSeparator()
	restart := systray.AddMenuItem("重启服务", "重启采集服务")
	autostart := systray.AddMenuItemCheckbox("开机自启", "登录时自动启动（点一下开关）", autostartEnabled())
	exit := systray.AddMenuItem("退出", "退出托盘并停止采集")
	if err := startChild(); err != nil {
		log.Printf("start child failed: %v", err)
	}
	go func() {
		for {
			select {
			case <-open.ClickedCh:
				openBrowser()
			case <-restart.ClickedCh:
				stopChild()
				if err := startChild(); err != nil {
					log.Printf("restart failed: %v", err)
				}
			case <-autostart.ClickedCh:
				on := !autostartEnabled()
				if err := setAutostart(on); err != nil {
					log.Printf("autostart toggle failed: %v", err)
				} else if on {
					autostart.Check()
				} else {
					autostart.Uncheck()
				}
			case <-exit.ClickedCh:
				systray.Quit()
			}
		}
	}()
}

func onExit() {
	stopChild()
}

func main() {
	flag.StringVar(&exePath, "exe", "", "path to basalt-cost.exe")
	flag.StringVar(&serveArg, "serve", "0.0.0.0:8089", "listen address for basalt-cost")
	flag.StringVar(&dataDir, "data", "", "data directory for basalt-cost (default: data next to the exe)")
	var autostartFlag string
	flag.StringVar(&autostartFlag, "autostart", "", "on|off|status: set or query login autostart and exit")
	flag.Parse()
	if autostartFlag != "" {
		switch autostartFlag {
		case "status":
			fmt.Println(autostartEnabled())
		case "on", "off":
			if err := setAutostart(autostartFlag == "on"); err != nil {
				log.Fatal(err)
			}
		default:
			log.Fatalf("bad -autostart value %q (want on|off|status)", autostartFlag)
		}
		return
	}
	if exePath == "" {
		exe, err := os.Executable()
		if err != nil {
			log.Fatal(err)
		}
		exePath = filepath.Join(filepath.Dir(exe), "basalt-cost.exe")
	}
	if dataDir == "" {
		dataDir = filepath.Join(filepath.Dir(exePath), "data")
	}
	if _, err := os.Stat(exePath); err != nil {
		log.Fatalf("basalt-cost.exe not found: %s", exePath)
	}
	webURL = browserURL(trayServe())
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		<-sig
		systray.Quit()
	}()
	systray.Run(onReady, onExit)
}
