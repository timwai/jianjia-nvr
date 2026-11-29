# 见家 NVR · Jianjia NVR

面向小米摄像头的本地录像管理：实时观看、时间轴回放、多录像库、S3 备份与配置恢复。

基于 [go2rtc](https://github.com/AlexxIT/go2rtc) 与本仓库的 Xiaomi LAN / relay 接入能力开发，保留小米、RTSP / HTTP、WebRTC 与媒体转换所需协议及 MIT 许可。无关品牌集成、隧道模块和旧管理页面已移除。[README.go2rtc.md](README.go2rtc.md) 是上游历史文档，其中的品牌接入和旧界面不再代表本项目功能。

> 当前为本地首版：已验证真实多镜头短时录像、回放和恢复。24 小时稳定性、真实拔盘、NAS 与外部 S3 厂商兼容性尚待验证。

## 功能

- 小米摄像头局域网 / 中继观看，双镜头分别录像，重复连接合并为同一通道。
- 每台物理设备有独立页面，统一查看实时、回放、设备控制与录像设置；双镜头在设备内切换。
- 持续连接、约 60 秒关键帧分片，原始音视频复制到 MKV。
- 本地目录、NAS 挂载目录、外置目录、S3 兼容对象存储。
- 多副本时间轴、时间定位、片段标记、原始下载、MP4 回放与裁切导出。
- 跨库备份、SHA-256 校验、未上传副本保留、清单重建索引。
- 一致性配置/索引恢复包、恢复预览、暂停与只读保护、回滚。
- 实际媒体健康检查、抽样解码、告警合并、静默和站内恢复通知；支持单条清除、清理已恢复、清空告警与通知。
- 浅色 / 深色界面，本机多用户登录，管理员 / 成员 / 只读角色及通道权限。
- 小米账号密码、图形验证码和二次验证授权，读取设备列表并导入通道。

## 本地启动

准备 Go 1.26+、Node.js 22.12+、FFmpeg 和 FFprobe。FFmpeg 需要 libx264、AAC、Matroska 支持。

~~~sh
git clone https://github.com/timwai/jianjia-nvr.git
cd jianjia-nvr
npm --prefix web/platform ci
npm --prefix web/platform run build
go build -o jianjia-nvr .
cp config/jianjia-nvr.example.yaml jianjia-nvr.yaml
./jianjia-nvr -config jianjia-nvr.yaml
~~~

编辑配置中的 Xiaomi 账号引用、摄像头及存储目录。账号令牌和 S3 密钥通过本机配置或环境变量提供，不要写入 Git。

打开 [本地管理界面](http://127.0.0.1:11984/)，根地址会自动进入见家；原 `/platform/` 地址继续有效。首次访问需在服务所在电脑创建本机管理员，不设默认密码。本机账号独立于小米账号。在“账号管理”中授权小米账号或读取原配置中的账号，再到“设置”中选择目标库并手动启用录像。首次启动默认暂停录像。

## 检查

~~~sh
go test -race ./internal/platform ./internal/api/... ./internal/webrtc ./internal/xiaomi ./pkg/xiaomi/... ./cmd/xiaomi-probe
go test -race ./internal/streams -run TestProducerDialObserver
go vet ./internal/platform
npm --prefix web/platform run build
~~~

独立本机 S3 服务测试使用 `JIANJIA_TEST_S3`，示例见 [运行说明](docs/xiaomi-platform/implementation.md)。普通测试无需摄像头账号，也不连接真实设备。

GitHub Actions 对本项目范围执行回归、S3 集成、前端构建和跨平台编译。镜像通过独立的 `Jianjia NVR Image` 工作流手动发布，目标为 `ghcr.io/timwai/jianjia-nvr`，支持 amd64 / arm64，两个架构通过容器检查后才更新 `latest`。上游工作流保存在 [.github/upstream-workflows](.github/upstream-workflows)，不在新项目中执行。

## 文档

- [运行与配置](docs/xiaomi-platform/implementation.md)
- [登录、角色与小米授权](docs/xiaomi-platform/accounts.md)
- [Docker 镜像与运行](docs/xiaomi-platform/docker.md)
- [设计与范围](docs/xiaomi-platform/design.md)
- [真实本地测试](docs/xiaomi-platform/local-testing.md)
- [代码自审与修复验证](docs/xiaomi-platform/code-review.md)

全仓旧测试仍有基线失败，已与原提交对比记录；专项检查不会把这些问题伪装成通过。工程模块路径继续保留 `github.com/AlexxIT/go2rtc`，以保持继承代码的兼容性。

## 许可与致谢

遵循 [MIT License](LICENSE)，保留 go2rtc 原作者 Alexey Khit 的版权声明。见家 NVR 是基于 go2rtc 的独立衍生项目。
