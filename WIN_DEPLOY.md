# Oasis Windows Agent 接入与配套补丁说明

> 本分支（`win-agent-deploy`）基于上游 `Avalonbtc/oasis` commit `c002f40`，已移除全部私有环境信息（无固定矿池、钱包、IP 或凭据），可直接给部署工具或 AI 助手读取执行。

---

## 1. 下载预编译 Windows Agent

Release 页面：
- https://github.com/lin00001/oasis/releases/tag/win-agent-v2.0.0

直接下载：
- 可执行文件：`https://github.com/lin00001/oasis/releases/download/win-agent-v2.0.0/oasis-agent-windows-amd64.exe`
- SHA-256 校验：`https://github.com/lin00001/oasis/releases/download/win-agent-v2.0.0/oasis-agent-windows-amd64.exe.sha256`

校验示例（PowerShell）：
```powershell
Get-FileHash -Algorithm SHA256 C:\oasis\oasis-agent.exe
```

---

## 2. 本分支包含的改动清单

### 2.1 Windows Agent（`oasis-agent-windows-amd64.exe`）
| 文件 | 说明 |
|---|---|
| `internal/agent/sysinfo_windows.go` | 新增 Windows 系统采集（仅用标准库调 `kernel32.dll`）：`uptime_sec`、`cpu_pct`、`load`（1/5/15 分钟指数移动平均）、`memory_total_b`/`memory_used_b`、`addresses`（IPv4）、`logical_cpus` |
| `internal/agent/sysinfo_other.go` | 构建标签改为 `//go:build !linux && !windows` |
| `internal/agent/xmrig_win.go` | 读取本机 xmrig HTTP API（默认 `http://127.0.0.1:18080/1/summary`，可通过环境变量 `OASIS_WIN_XMRIG_API` 覆盖），动态解析 `connection.pool` 与 `connection.tls`，上报算力、accepted/rejected、uptime、version、矿池 |
| `internal/agent/xmrig_other.go` | 非 Windows 平台空实现 |
| `internal/agent/wsclient.go` | 在 `runOnce` 遥测上报中追加 `externalXmrigMetrics(sessCtx)` |

### 2.2 服务端与前端配套补丁（可选但推荐）
| 文件 | 说明 |
|---|---|
| `internal/bmc/ipmi.go` | 新增 `pmbusPowerReading()` 并提前到 `if watts != nil` 之外：无论 DCMI 返回异常高值、`0 W` 或不支持，只要存在 `PMBPower*` 传感器就优先使用 PMBus 功耗 |
| `internal/fleet/service.go` | 当 Agent 未上报 `system.cpu_temp_c`（如 Windows 主机）时，用 BMC 传感器中 `kind=temp` 的最高正温度回退填充（适用于 ES CPU 传感器为 `na` 的场景） |
| `internal/store/db/fleet.sql.go` | 3 个查询（`GetMachineWithStatus` / `GetMachineSummaryWithStatus` / `ListMachinesWithStatus`）同步在 SQL 中计算上述 BMC 最高温回退 |
| `internal/api/telemetry_handlers.go` | `overlayLiveTelemetry` 中新增 `withLiveTempFallback`，防止 live 遥测覆盖 DB 回退的 `cpu_temp_c` |
| `apps/web/src/hooks/useOasisStream.ts` | 前端 SSE `telemetry.delta` 合并时保留已有 `cpu_temp_c`，防止被不含温度的增量包抹成 `—` |
| `internal/agent/apply.go` | 移除同飞行表多 `hive-custom` 冲突检查（支持 CPU + GPU 同时使用 `hive-custom`） |
| `apps/web/src/components/Chart.tsx` | 改用 `ResizeObserver` 按容器实际宽度 1:1 渲染 SVG，移除 `preserveAspectRatio="none"`，使用 `niceStep` 均匀 Y 轴刻度与 3% 最小跨度保护 |

---

## 3. 将 Windows 矿机接入 Oasis 主控（分步操作）

### 前置条件
1. Windows 机能访问目标 Oasis 主控地址（例如 `http://<SERVER_HOST>:8088` 或带受信任证书的 `https://<SERVER_DOMAIN>`；避免未受信任的自签 HTTPS）。
2. 从目标 Oasis 主控网页 **「矿机 → 接入」** 或 `GET /api/v1/farms` 获取 `<FARM_HASH>`。
3. 若需采集 XMR 算力，Windows 机的 xmrig 启动参数需包含：
   ```text
   --http-port 18080 --http-host 127.0.0.1
   ```
   （如使用其他端口/地址，设置系统环境变量 `OASIS_WIN_XMRIG_API=http://<HOST>:<PORT>/1/summary`）

### 步骤 1：向目标主控注册机器，获取一次性凭据
```bash
curl -X POST "<SERVER_URL>/api/v1/enroll" \
  -H "Content-Type: application/json" \
  -d '{"farm_hash":"<FARM_HASH>","hostname":"<MACHINE_NAME>","host":"<WINDOWS_IP>","arch":"amd64"}'
```
记录返回 JSON 中的 `machine_id` 和 `agent_token`。

### 步骤 2：放置程序与配置文件
将 `oasis-agent-windows-amd64.exe` 保存为 `C:\oasis\oasis-agent.exe`，并创建 `C:\oasis\agent.json`：
```json
{
  "server_url": "<SERVER_URL>",
  "machine_id": "<MACHINE_ID>",
  "agent_token": "<AGENT_TOKEN>",
  "data_dir": "C:\\oasis\\data",
  "run_dir": "C:\\oasis\\run",
  "bin_path": "C:\\oasis\\oasis-agent.exe"
}
```

> **若需让同一台 Windows 机同时接入两套 Oasis 主控**：为第二套系统使用独立目录（如 `C:\oasis2\`，并将 `data_dir`、`run_dir`、`bin_path` 全部改为 `C:\oasis2\...`）和独立计划任务名（如 `OasisAgent2`），两者互不干扰。

### 步骤 3：注册开机自启计划任务并立即启动（管理员 CMD）
```bat
schtasks /Create /TN OasisAgent /TR "C:\oasis\oasis-agent.exe run --config C:\oasis\agent.json" /SC ONSTART /RU SYSTEM /F
schtasks /Run /TN OasisAgent
```

### 步骤 4：配置 BMC（可选）
若该 Windows 机有 IPMI/BMC，可在 Oasis 网页编辑该机器填入：
- `provider`: `ipmi`
- `url`: `https://<BMC_IP>`
- `username`: `<BMC_USER>`
- `password`: `<BMC_PASSWORD>`

---

## 4. 在目标 Oasis 主控上打入服务端/前端补丁（可选）

如果目标主控是官方原版且希望同时获得：
- **BMC 最高温回退到 `CPU` 温度**（Windows 机或 ES CPU）
- **DCMI 返回 `0 W` 或错误值时优先采用 `PMBPower*` 功耗**
- **算力趋势图 1:1 比例与均匀 Y 轴刻度**

可在目标主控的 Oasis 源码目录参考本分支对应文件合入后重编部署：
```bash
# 编译服务端（输出到临时文件再原子替换，勿直接 cp 覆盖运行中二进制）
go build -o /tmp/oasis-server-new ./cmd/server
cp /tmp/oasis-server-new /opt/oasis/current/bin/oasis-server.new
chmod 755 /opt/oasis/current/bin/oasis-server.new
mv -f /opt/oasis/current/bin/oasis-server.new /opt/oasis/current/bin/oasis-server
systemctl restart oasis-server

# 编译前端（注意保留原有 web/dist/pkg 和 downloads 目录）
cd apps/web && npm run build
```

若需从本分支自行重编 Windows Agent：
```bash
GOOS=windows GOARCH=amd64 go build -o oasis-agent-windows-amd64.exe ./cmd/agent
```

---

## 5. 已知限制
- Windows Agent 目前支持：在线状态、基础硬件信息、CPU 占用/负载（1/5/15m EMA）、内存、IPv4 地址、运行时间、`cmd /C` 远程命令、本机 xmrig HTTP API 算力与矿池上报。
- 不支持在 Windows 上由飞行表自动拉起/管理矿工进程（`runner` 仅 Linux 实现）。
- 若目标机器的 BMC 读不到 CPU 温度，服务端回退显示的是 BMC 传感器中的最高温度（通常是 DIMM 温度）。
