# basalt-cost

统计 Basalt 服务端（默认 `http://<basalt-host>:8088`）每小时的 token 消耗与 GPU 功耗，
按电价 **0.83 元/kWh**（`-price` 可改）算电费与**每 token 成本**。纯 Go 标准库，单二进制。

## 数据源

订阅 SSE `GET /api/state/stream`（约 1 Hz，无需鉴权；如需用 `-key` 传 Bearer）：

- `totals`：服务端累计计数（`requests` / `prompt` / `reused` / `written`）——小时 token 取**相邻样本差分**，
  不是读历史接口（`api/monitor` 只是 100 条环形缓冲，不适合做账）。
- `hardware.gpus[].power`：各 GPU 瞬时瓦数——能量用**梯形积分**（相邻样本平均功率 × 间隔秒）。

采集先落 `samples.jsonl`（事实源，一行一个样本），报表由样本离线重算，可随时重跑。

## 口径

| 项 | 规则 |
|---|---|
| 小时桶 | `-tz`（默认 `Local`），能量按区间**起始**小时记账，token 按显示差分的样本小时记账（1 Hz 下差 <1 s） |
| 断流 | 间隔 > `-max-gap`（默认 10 s）只计观测时长、不猜能量，记 `gaps`；`coverage = integrated/observed` |
| 重启 | `started` 变化或累计计数回落时，该区间 token 差分丢弃、记 `resets`；能量不受影响 |
| 成本 | `cost_yuan = energy_kwh × price`；`每 1k Token = cost / tokens × 1000`（HTML 另给每 token） |
| Token 定义 | `total = prompt + written`（输出）；`new_read = prompt − reused`（扣除命中缓存的复用部分） |

只算 GPU 功率。如需把 CPU/PSU 的固定估算也算进去：`-extra-power-w 80`（恒定加到每样本功率）。

## 用法

```powershell
# 长期采集（Ctrl+C / SIGTERM 停，断流自动指数退避重连）
.\basalt-cost.exe -url http://<basalt-host>:8088 -out data

# 只采 1 小时验证
.\basalt-cost.exe -duration 1h -out data

# 只从已有样本重算报表
.\basalt-cost.exe -input data/samples.jsonl -out data
```

输出（`data/`）：`samples.jsonl`、`hourly.csv`（每小时一行）、`summary.json`（全量汇总）、`report.html`（打开即看）。
采集时每 `-flush-every`（默认 60 s）自动刷新报表；文件先写 `.tmp` 再 Rename，不会出现半截文件。

## 每日报表（daily.csv）

`daily.csv` 按 `-tz` 的自然日聚合 `hourly` 桶，日期升序：分项 token、`energy_wh`、`integrated_s`、`observed_s`、`cost_yuan` 求和，`energy_kwh = energy_wh/1000`，`avg_power_w = energy_wh*3600/integrated_s`，`coverage = integrated_s/observed_s`。

- 每日 `cost_per_1k_*` 是**加权**口径：当日总电费 ÷ 当日该类 token 总数 ×1000，不是各小时 `cost_per_1k_*` 的算术平均。
- `p99_cost_per_1k_*` 是当日各小时对应 `cost_per_1k_*`（仅非缺省小时）的最近秩百分位：排序后取 `index = ceil(0.99*n)-1`；无数据时缺省（CSV 空单元格）。
- 该类 token ≤ 0 时 `cost_per_1k_*` 缺省（同 hourly 口径）。

## SQLite 镜像（`-db`）

```powershell
.\basalt-cost.exe -input data/samples.jsonl -out data -db data/basalt-cost.db
.\basalt-cost.exe -input data/samples.jsonl -out data -db ""   # 关闭数据库
```

- 默认 `-db <out>/basalt-cost.db`；显式 `-db ""` 关闭。
- 只存**聚合**：`hourly` 表（主键 `hour`，RFC3339）与 `daily` 表（主键 `date`），列与 CSV 一一对应，成本列 `REAL` 可空（NULL）。写入在 `flushReports` 文件写完后、单事务批量 upsert（`INSERT ... ON CONFLICT ... DO UPDATE`），失败仅记日志、不中断采集；采集热路径不碰数据库。
- 1 Hz 原始样本不进库：进库会膨胀文件并与采集写入争锁；`samples.jsonl` 仍是事实源，数据库只是可查询的聚合副本。`CREATE TABLE IF NOT EXISTS`，不删旧库。

## Web 界面与 HTTP API（`-serve`）

```powershell
# 采集时同时开服务（goroutine，Ctrl+C 时关闭）
.\basalt-cost.exe -url http://<basalt-host>:8088 -out data -serve 127.0.0.1:8089

# 只从已有样本开服务：先 flush 一次，再阻塞到 Ctrl+C
.\basalt-cost.exe -input data/samples.jsonl -out data -serve 127.0.0.1:8089
```

启动前先 `net.Listen` 预校验：端口占用或地址非法立即非零退出。`-input` + `-serve` 时 HTTP 读的是 `-input` 文件（与 flush 一致），不是 `cfg.SamplesPath`（`<out>/samples.jsonl`）；采集模式读 `cfg.SamplesPath`。

| 端点 | 说明 |
|---|---|
| `GET /` | 内嵌的 `web/index.html` |
| `GET /api/hourly.json` | 小时聚合数组（`cost_per_1k_*` 缺省规则同 CSV） |
| `GET /api/daily.json` | 每日聚合数组（含加权 `cost_per_1k_*` 与 `p99_*`） |
| `GET /api/summary.json` | 全量汇总（同 `summary.json`） |
| `GET /api/db/status.json` | `{enabled, db_path, last_write, hourly_rows, daily_rows}`；`-db ""` 时 `enabled:false`、`last_write:null`、行数 0 |

所有 JSON 端点每次请求现读样本文件重新聚合，`HTTP 200` + `Content-Type: application/json; charset=utf-8`。

分项价格按阶段能量分摊：缓存输入用缓存 Wh、未缓存输入（新读）用新读 Wh、输出用生成 Wh；读入能量按 token 增量分给缓存/新读（默认缓存权重 0，写缓存的成本在新读价里），空闲与未分摊能量不计入分项。

```powershell
go build -o basalt-cost.exe .
go test ./...
```
