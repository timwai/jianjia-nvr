# 见家 NVR 代码自审与验证

审查日期：2026-11-28。审查起点：首版实现 `6eeb362`，基于 Xiaomi 分支的 `c87a431`。范围包括录像归档、多库备份、恢复、配额、并发写入、前端交互和新仓库构建流程。

## 已闭环的问题

首先用六个回归用例复现原实现的问题，确认失败，再修复并复跑。第二轮继续检查异常退出、配置并发修改和资源边界，共新增 19 个回归用例。以下问题均已修复并验证：

| 问题 | 影响 | 修复与证据 |
| --- | --- | --- |
| 恢复包上传失败后，重试因本地文件已存在而失败 | 无法恢复备份任务 | 原子生成 ZIP，验证完整性后复用原快照；`TestReviewSnapshotRetryReusesCompletedArchive` |
| 本地源录像损坏后，复制仍可索引为正常副本 | 备份传播损坏内容 | 复制前检查原大小及 SHA-256；`TestReviewCopyRejectsCorruptLocalSource` |
| 导出只检查内部缺口，缺失首尾仍返回成功；重叠分片重复播放 | 导出结果与所选时段不符 | 按整个区间检查覆盖并裁掉重叠，输入保留毫秒；两个 Export 回归用例 |
| 队列满时待归档录像只有重启才能恢复 | 上传积压不能自动消退 | 周期性重新入队；完成状态先落盘，再释放暂存；队列饱和与崩溃遗留回归用例 |
| 健康检测写回旧状态，单个成功上传清除了其他失败的告警 | 重启后状态失真、告警过早恢复 | 保存最新健康状态，按同库全部未完成归档判断恢复；对应 Health 与 HealthyIngest 用例 |
| 存储检测结束后把旧配置写回，覆盖用户编辑 | 用户修改丢失 | 配置匹配后才更新状态，冲突返回 409；`TestReviewLibraryProbeCannotUndoConcurrentEdit` |
| 旧清理任务忽略刚修改的只读开关，录制继续向只读库暂存 | 只读保护失效 | 写入和清理读取当前库配置，只读时停止录制；两个 ReadOnly 回归用例 |
| 恢复回滚后，新增摄像头源残留于运行时或下次启动 | 回滚不完整 | 同步受平台管理的源与数据库通道，保护原配置源；RestoreRollback 回归用例 |
| 恢复清单的摘要可影响缓存路径；ZIP 中 JSON 尾部未读完 | 目录约束或完整性校验不足 | 限定摘要为 64 位十六进制，完整读取并拒绝多余 JSON，排除包含运行目录的库；三个 Rejects 回归用例 |
| 转码输出在结束前无配额限制，失败遗留占用空间 | 本地磁盘可能持续增长 | 运行中检查预算并终止 FFmpeg，清理失败任务目录，恢复包计入预算；实际 FFmpeg 预算用例与 FailedClip 用例 |
| 每次 S3 操作创建新的 HTTP 连接池 | 长期运行累积连接资源 | 按库配置复用客户端，替换、删除、关闭时释放连接；ProbeReusesTransport 用例 |
| 源参数通过字符串包含判断接受非法选项 | 参数验证不准确 | region / transport / quality 使用精确允许值；SourceOptions 用例 |
| 轮询重置全部摄像头筛选；旧查询和旧回放响应覆盖新选择 | 用户所选内容跳变 | 初始化只执行一次，请求序号与回放任务隔离；本机浏览器验证 |
| 浏览器返回只更新地址，界面未同步 | 导航状态不一致 | 监听 hashchange，清理监听器及轮询；本机浏览器返回验证 |
| 信息提示计入故障数 | 故障数量误导 | 信息告警记为 notice，历史提示迁移；本机告警中心验证 |

回归源码：[review_regression_test.go](../../internal/platform/review_regression_test.go)、[review_security_test.go](../../internal/platform/review_security_test.go)。

## 本地验证结果

- 平台原有 16 项与新增 19 项，共 35 项通过。开启 race detector，并通过独立本机 SeaweedFS 4.02 执行 S3 上传、读取、清单重建等集成检查。
- Xiaomi 接入、协议包、诊断命令测试通过；媒体拨号观察者专项测试通过；本项目范围 `go vet` 通过。
- Vue / TypeScript 生产构建通过，产物嵌入 Go 二进制。本机 Go 构建及 Linux amd64 / arm64、Windows amd64 交叉编译通过。
- 浏览器使用最新生产二进制验证：全部摄像头筛选保留，30 个已有逻辑分片可见，C700 的 1920×1080 回放可播放，毫秒时间范围保留，返回导航同步，无新增控制台错误。
- 真实摄像头短时录制和多镜头、S3 副本、恢复的详细历史证据见 [local-testing.md](local-testing.md)。本次复用本地录像验证回放，未在 NAS 上测试。

主要复现命令：

~~~sh
JIANJIA_TEST_S3=http://127.0.0.1:19333 go test -race -count=1 ./internal/platform ./internal/xiaomi ./pkg/xiaomi/... ./cmd/xiaomi-probe
go test -race ./internal/streams -run TestProducerDialObserver
go vet ./internal/platform ./internal/xiaomi ./cmd/xiaomi-probe
npm --prefix web/platform ci
npm --prefix web/platform run build
go build -o jianjia-nvr .
~~~

## 基线与未完成验证

全仓 `go test ./...` 仍失败。对比修改前的本地基线，失败的包集合保持一致：internal/ffmpeg、internal/streams、pkg/aac、pkg/core、pkg/creds、pkg/hap/camera、pkg/hap/hds、pkg/hap/tlv8、pkg/ivideon、pkg/tuya。上述旧测试未被删除或改成跳过，CI 明确执行本项目范围的专项检查，不能将其解读为全仓测试通过。

尚未验证 24 小时持续录制、真实拔盘与断电、NAS、真实外部 S3 厂商、长时间媒体时钟漂移。转码检查以短周期进行，配额并非文件系统硬限制。当前结果支持本地首版评审，不代表以上稳定性场景已经完成。

## 独立仓库整理

- 项目名称为“见家 NVR / Jianjia NVR”，入口 README、示例配置、前端标题及构建产物采用新名称。保留 go2rtc MIT 声明、原文档和兼容的 Go 模块路径。
- 真实账号、令牌、录像、日志、数据库仅保存在忽略目录，示例只使用占位符。审查提交前扫描全部可达历史的 4,679 个 blob，未发现本次提供的 Xiaomi 令牌或相同格式令牌。
- 补充 `.dockerignore`，构建上下文排除本地配置和运行数据。原镜像发布工作流归档，新 CI 仅测试及上传构建产物，不向旧镜像命名空间发布。
- GitHub CI 的实际执行状态以新仓库 Actions 为准；本地测试结果和远端运行结果分别记录，避免把尚未执行的检查标为通过。

## 原型接入与账号功能复审

在 `codex/jianjia-prototype-ui` 接入用户提供的新版 HTML 设计，提取本地 SVG 和主题变量，保留原 Vue 数据与录像流程。另行实现多用户、通道授权、小米登录 / 验证码 / 设备导入。身份数据独立保存，不混入原录像恢复包。详情见 [accounts.md](accounts.md)。

新增 7 项平台账号测试，以及 API 启动保护、独立 go2rtc 兼容、WebSocket 会话撤销、Cloud 请求上下文隔离 5 项测试。浏览器发现并修复了弹窗定位、只读用户多余查询与导航状态问题；进一步自审修复了已撤销管理员的旧请求并发写入，以及取消授权后会话未释放的问题。

使用隔离身份库验证真实账号设备读取、C700 幂等导入、已有 1080p 回放和受限用户实时观看；图形 / 二次验证码使用模拟云端回归，未触发真实账号二次验证。

成员的导出状态和下载链接直接显示在录像页，避免成员因无管理菜单而拿不到完成文件。HTTP WebRTC 与 WebSocket WebRTC 均绑定会话撤销检查，并对原始录像及任务下载设置禁止缓存。
