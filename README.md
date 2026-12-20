# 福利中心插件

福利中心提供每日签到和福利余额兑换。插件 ID 为 `tokenflux.welfare`，目标宿主为 `kiroo92/TokenRouter-plugin-data` v0.7.6 或支持相同 SDK 和 DataDir 契约的后续版本。Go SDK 保留上游 import 路径，使用该仓库的 `plugin-sdk/go/v0.3.0`；Web SDK 保持 `0.2.0`。

## 安装

先停用福利插件，将宿主升级到 v0.7.6 或更高版本，再升级插件并启用。升级沿用原插件 ID 和 DataDir，旧福利余额可继续兑换。

从 0.1.6 或更早版本更新时，先在原来源设置中将 Ed25519 公钥替换为下方的新公钥，再刷新索引。0.1.7 轮换索引签名密钥，来源 URL 继续使用下方地址。

推荐添加自建来源，宿主会选择当前平台安装包，后续可从同一来源检查更新。

- 名称：福利中心 · kiroo92
- 来源 URL：`https://github.com/kiroo92/tr-plugin-welfare/releases/latest/download/index.json`
- Ed25519 公钥：`5btRy1osQ/Xlxjy/bRBECOaWiGHENnpWz7RuOIk5usg=`
- 发布页：https://github.com/kiroo92/tr-plugin-welfare/releases

1. 在管理员插件管理的来源设置中填写上述 URL 和公钥，启用后刷新，在发现页安装「福利中心」。也可以选择宿主平台对应的 `tokenflux.welfare-0.2.1-<os>-<arch>.tar.gz` 手动上传。
2. 授予 `payment.read`、`wallet.credit`、`wallet.read`、`user.lookup`、`user.email` 权限。从 0.1.x 升级时接受新权限 `payment.read`，用于读取当前用户自己的充值订单。
3. 在插件配置表单设置活动规则；再检查宿主的钱包入账限额，最后启用插件。
4. 用户菜单出现「福利中心」，管理员菜单出现「福利管理」。

**钱包限额必须单独检查。** 宿主默认每笔仅允许入账 $1、每用户每日 $5、插件每日合计 $200。直接兑换 $3 会受每笔限额阻挡。请按实际活动预算设置安装项的钱包限额，字段为：

```json
{
  "wallet": {
    "max_credit_per_op": 50,
    "max_credit_per_user_per_day": 100,
    "max_credit_per_day": 1000
  }
}
```

这是限额配置示例，不是活动预算建议。宿主钱包上限始终独立生效，不能通过插件的兑换上限绕过。金额超出宿主接口支持的 $9,999,999.99999999 时，插件在扣款前拒绝。

来源使用 GitHub Releases 分发；宿主服务器需要能访问 github.com 及其发行资产下载主机。索引和 `.sig` 必须来自同一次发布；发布后不替换同版本安装包，新版本使用新的版本号。

## 活动配置

按北京时间（UTC+8）计算日和自然月。本月有一笔已完成且金额大于零的余额充值订单，即可每天签到一次。购买订阅、待支付订单和已退款订单不计入资格。服务端在提交签到时重新校验充值，订单读取失败时用户仍可查看和兑换原福利余额。

每天签到领取随机福利金。一个自然月内按签到天数累计，漏签后可继续累计。满 7、14、30 天时分别解锁一档奖励。点击「立即领取」后，该档奖励才计入福利余额，并在福利记录中单独列出。可以在当月任意一天按任意顺序领取，每档限领一次。北京时间次月 1 日 0 点重置累计进度，上月未领的奖励到期，已入账的余额保留。

奖励金额以达标时的配置为准。调整金额只影响之后达标的用户。活动或签到暂停期间不能领取，恢复后仍在当月的可以继续领取。2 月最多达到 14 天档。

月历保留旧签到记录，升级当天已签的用户无需重签。累计天数从 0.2.0 的签到开始计算。0.2.0 已自动发放的月度奖励显示「已领取」，不会重复发放。月历上的每日金额来自原签到回执，月度收益合计也包含单独领取的奖励。

| 配置 | 默认值 / 含义 |
| --- | --- |
| enabled / checkin_enabled / exchange_enabled | 活动、签到、兑换开关，默认开启 |
| notice | 用户页公告，默认空 |
| random_min / random_max | 0.10 / 1.00，单位与宿主钱包一致，按分等概率抽取 |
| monthly_bonus7 / monthly_bonus14 / monthly_bonus30 | 1 / 3 / 5，设为 0 停用对应档位 |
| exchange_min / exchange_max / exchange_daily_limit | 最低 0.01，单次与每日上限默认 0，表示不限 |

配置由宿主保存，金额用十进制字符串，最多 8 位小数。兑换可预览当前调用者的钱包余额，读取失败时仍可兑换。用户和管理员都可以分页查看历史回执。管理员可用用户 ID 查询福利账户，展示完整用户名或邮箱，列表默认每页 20 条。

## 存储、重启与备份

本插件从 **0.1.6** 起使用纯 Go SQLite 驱动，将业务数据保存到 `DataDir/plugin.sqlite`。账户、完整账本、配置快照及钱包请求命名空间都在此数据库中；当前安装配置和真实钱包仍由宿主管理。

`Init` 要求 DataDir 非空、为现有可写的绝对目录，数据库必须为普通文件；目录不可用、数据库损坏或版本过新时明确报错，不回退当前目录、StateDir、安装目录或旧 KV。数据库采用 WAL、FULL 同步及带版本条件的原子写入。插件没有自建后台循环，维护任务仍由宿主调度；Shutdown 关闭数据库连接，不删除数据，测试在宿主清理目录前先关闭插件。StateDir 只供可丢弃缓存。

| 数据 | 保存位置 |
| --- | --- |
| 福利余额、累计统计、待完成兑换以及旧账户字段 | plugin.sqlite 的 records 表，accounts 集合 |
| 签到、累计奖励领取、兑换回执及历史抽奖和赠次记录 | plugin.sqlite 的 records 表，history 集合，每页 16 条，不裁剪旧记录 |
| 每笔操作对应的已验证配置快照 | plugin.sqlite 的 records 表，settings 集合，以 SHA-256 关联记录 |
| 钱包请求命名空间 | plugin.sqlite 的 records 表，metadata/identity；迁移和重启保留原值 |
| 迁移身份 | plugin.sqlite 的 migration 表及宿主 KV 的 metadata/sqlite_migration_v1 标记 |
| 正常安装的当前配置、权限与限额 | 宿主 plugin_installations |
| 钱包入账及永久幂等记录 | 宿主 plugin_ledger；真实余额由宿主钱包管理 |

金额仍以整数 1e-8 单位计算，通过 JSON 十进制字符串存入 SQLite，不改成浮点数。数据不设置过期时间，不限制为 300 条历史。账户、账本沿用原 JSON 格式和版本 CAS，保留已有请求重放及中断恢复机制。每次新记录先预留历史页，无法写入时在账户变更前失败；提交账户后发生账本错误则保留待写事件，下一次访问或每 5 分钟维护任务继续恢复。

兑换仍先预留福利金，再用原钱包幂等键入账。待完成兑换保留原金额和完整键，宿主已入账但响应丢失时不重复入账，也不在结果不确定时自动退款。钱包限额或暂不可用不会阻止签到；恢复可用条件后重试。浏览器 sessionStorage 只保留不确定请求的重试身份，不是业务存储。

### 旧 KV 数据如何迁移

1. 升级前停止旧版插件，并同时备份宿主数据库和 DataDir。升级由宿主停止旧进程后启动新版；禁止两版并行写入。
2. 首次启动按页读取旧 KV 的 accounts、history、settings、metadata/identity，在一个 SQLite 事务内导入。保留余额、次数、首签/连签、完整历史、待写事件、待完成兑换的金额和原钱包键；旧缓存不导入。
3. 提交前校验账户格式、历史序号完整性、配置快照哈希和兑换身份。源数据损坏或读取失败时回滚并拒绝接单；修复源数据或恢复备份后再启动，可重试迁移。
4. 数据库提交后才完成宿主迁移标记，完成标记前不开放业务接口。若在两步之间中断，重启继续完成标记，不重新覆盖已导入数据。旧 KV 业务键原样保留为冻结备份，后续业务只读写 SQLite；每次启动仅检查一个 KV 防回滚标记。
5. 若已经切换成功却丢失 SQLite，启动会明确要求恢复 DataDir 备份，拒绝悄悄导入陈旧 KV。不要手工删除 migration 表、宿主迁移标记或修改插件 ID 来绕过检查。

**迁移后不能直接降级至 0.1.5 或更早版本继续运营**：旧版会读取冻结的旧 KV，造成余额和历史回退。需要回滚时，应停服并恢复切换前同一时间点的宿主数据库与 DataDir，而非只换旧安装包。冻结 KV 不会自动同步新业务，也不等于新版数据库备份。

SQLite 业务记录不再消耗宿主 KV 的 5 万键 / 64 MiB 配额。首次迁移仍需要宿主允许创建一个小型迁移标记；若旧 KV 已达限额，应先备份并处理容量，再重试。SQLite 的容量取决于服务器磁盘，不会因为记录条数自动清空，也不代表无限容量；磁盘不足会拒绝写入，插件不会自动删除账本腾空间。

**停服后一起备份宿主 PostgreSQL 数据库和完整 DataDir。** 账户、配置、迁移标记、钱包幂等台账和真实钱包余额必须来自同一一致性时间点。SQLite 运行时可能还有 `plugin.sqlite-wal` 和 `plugin.sqlite-shm`，不能只复制运行中的主文件作为可靠备份；停服关闭数据库后再备份，或使用 SQLite 一致性备份工具并协调宿主数据快照。

普通卸载保留 DataDir；重新安装保留数据可继续读取。显式清除数据会由宿主清除 DataDir 和 KV；钱包台账按宿主规则处理。不要只删除 SQLite 或只清旧 KV，完整清除后会重新生成钱包命名空间。长期运营配置请使用宿主正常安装流程保存，开发目录模式的临时配置不能当成正式配置持久化。

## 构建与验证

需要 Go（按 go.mod 自动选择工具链）、Node.js 及 pnpm。go.mod 声明上游模块 `v0.2.1`、替换为 `github.com/kiroo92/TokenRouter-plugin-data/plugin-sdk/go v0.3.0` 并登记 trplugin 工具；构建脚本和 Makefile 使用 `go tool trplugin`，确保打包也使用该替换。可执行 `go list -m -json github.com/TokenFlux/TokenRouter/plugin-sdk/go` 检查 Replace 的实际来源。

本机重型检查串行执行，并限制 Go 为 2 CPU、单包并行和 1 GiB 软内存上限。Windows PowerShell 7.4+：

```powershell
$env:GOMAXPROCS="2"
$env:GOFLAGS="-p=1"
$env:GOMEMLIMIT="1GiB"
./build.ps1
```

Linux/macOS 安装 make 后：

```sh
GOMAXPROCS=2 GOFLAGS=-p=1 GOMEMLIMIT=1GiB make test pack
```

构建产生 Linux amd64/arm64、macOS amd64/arm64、Windows amd64 共五个平台包，SDK CLI 校验归档结构和校验和。`release/checksums.txt` 可检查文件传输完整性。Windows 脚本运行 Go 测试、vet 和前端逻辑测试、类型检查/构建；竞态检测需要额外安装可用 C 编译器并执行 `CGO_ENABLED=1 go test -race ./...`。

本地页面联调（测试数据不会写入真实宿主数据库）：

```powershell
$env:WELFARE_BROWSER_TEST='1'
# 如需测试领取，可启用下行。测试账户已签到 13 天，7 天奖励已领。
# $env:WELFARE_BROWSER_MILESTONES='1'
go test ./internal/app -run '^TestBrowserServer$' -count=1 -v -timeout=20m
# 另开终端
pnpm --dir web dev --host 127.0.0.1 --port 5174 --strictPort
```

浏览器访问 `http://127.0.0.1:5174`。页面通过 SDK 测试宿主调用实际 Go 接口。成功充值订单和钱包余额都是测试数据。测试钱包通过 `GET http://127.0.0.1:18189/__test/wallet` 核对。`POST /__test/stop` 结束联调服务。开发桥接和预览弹窗样式不会进入生产包。

测试覆盖充值订单类型和时区边界、月度累计、并发重放、余额继承、满库、入账后中断及完整历史分页。迁移测试覆盖超过 300 条旧账本、超过 500 个账户、原兑换键恢复、导入重试及避免误读陈旧 KV。SDK 测试宿主为每个测试创建独立目录，验证实际 SQLite 重开。

真实 TokenRouter v0.7.6 + PostgreSQL 的线上升级、整机重启、卸载保留或清除 DataDir，以及一致性备份恢复仍待实测。
