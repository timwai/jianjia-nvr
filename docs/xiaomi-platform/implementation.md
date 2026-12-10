# 见家本地首版

见家 NVR 基于 go2rtc 与 xiaomi-remote 的 c87a431 开发。入口 /platform/，通过 platform.enabled 显式启用。首版实现后的自审记录见 [code-review.md](code-review.md)。

## 本次实现

- 中文管理界面：总览、实时画面、录像回放、录像库、备份任务、设置及告警中心。
- 管理员可控制 C700、069a01、CW501D 双摄和 IPC019 的上下左右与停止，支持 CS2 局域网和中继；C700、CW501D 可调用米家已有常看位置，见 [摄像头控制](camera-controls.md)。
- 按设备和镜头合并 Xiaomi 视频源，支持手动选择 C700 局域网或中继连接、双镜头分别观看和录像。
- 每通道持续录制，默认约 60 秒、关键帧边界切片，原始音视频直接复制到 MKV。UTC 索引使用实际分片起止时间。
- 本地目录、已挂载目录、外置目录、S3 兼容存储、WebDAV 与 SMB 共享驱动。库有独立配额、保留天数和写入开关。
- 完成分片先暂存，目标库写入后完整回读校验 SHA-256，再保存恢复清单与索引，最后释放暂存。失败保留唯一源文件，有限自动重试并支持手动重试。
- 多副本合并时间轴；按日期、通道和库查询，按时间定位、标记、原始文件下载。回放检测浏览器能力，优先仅封装原画为 MP4；需要兼容时生成最高 720p 的 H.264/AAC 分段流，首段生成后即可播放。MP4 导出保留原分辨率并精确裁切。连续播放遇到已知缺口会停止；导出检查所选范围的开头、内部和结尾，缺少覆盖则拒绝，重叠分片会裁掉重复时间。
- 手动或按小时间隔跨库复制，重试时跳过经过重新校验的已有副本。文件库和对象库都可扫描清单、幂等重建索引。
- SQLite WAL，一致性恢复包包含数据库快照、设备连接描述、库、策略、标记和时间轴。小米授权令牌、密码、S3 密钥不进入恢复包。
- 恢复先预览；预览后配置变化会拒绝应用。应用前保存回滚点，导入使用事务，恢复的录像和备份策略全部暂停，库保持只读、等待手动检查。恢复不会删除原视频。
- 健康依据实际媒体进展、分片完成时间和抽样解码。持久告警覆盖媒体停滞、分片未完成、可识别的授权失败、库不可用、配额、上传和任务失败。
- 告警合并，确认独立于恢复，单条静默、跨日静默与恢复通知。站内通知保留最近 30 天、最多 500 条。
- 目录身份标记验证挂载，os.Root 限制文件越界，拒绝重叠目录/对象前缀。保留策略保护未完成备份所需的源分片。

## 构建和启动

需要 Go 1.26 及以上、FFmpeg、FFprobe。FFmpeg 需支持 Matroska、H.264 与 AAC 编码。前端 Vue 3 / TypeScript / Vite 的生产文件嵌入 Go 二进制。

在仓库根目录执行：

~~~sh
npm --prefix web/platform ci
npm --prefix web/platform run build
go build -o jianjia-nvr .
./jianjia-nvr -config /绝对路径/jianjia-nvr.yaml
~~~

在已有 streams / xiaomi 配置中加入下列内容，保留原有摄像头和账号信息：

~~~yaml
api:
  listen: 127.0.0.1:11984
rtsp:
  listen: 127.0.0.1:11554
webrtc:
  listen: 127.0.0.1:11555

platform:
  enabled: true
  data_dir: /绝对路径/见家运行数据
  segment_seconds: 60
  cache_bytes: 21474836480
  library_roots:
    - /绝对路径/录像根目录
  credentials:
    archive:
      access_key: "${S3_ACCESS_KEY}"
      secret_key: "${S3_SECRET_KEY}"
~~~

打开 http://127.0.0.1:11984/platform/。首次创建“日常录像库”，摄像头默认暂停录像。在“设置”中选择目标库、连接后启用。

本次私有实测配置为 .local-platform/go2rtc.json，权限 0600，并被 Git 忽略。不要加入版本控制。S3 存储桶应提前创建。已有配置中的凭据引用（例如 archive）保持兼容；新库可直接在页面填写凭据。

### WebDAV 与页面凭据

在“录像库 → 添加录像库”中选择 WebDAV，填写服务地址、录像目录、用户名和密码（也可使用服务提供的应用专用密码）。服务地址应为最终 WebDAV 目录，例如 `https://dav.example.com/remote.php/dav/files/user`，不包含账号、查询参数或片段。录像目录相对于服务地址，留空时自动分配 `jianjia/<库ID>`。WebDAV 服务目录必须已经存在；分片的子目录由应用创建。添加后运行“检测”，确认可写入、读取和删除，再用于录像或备份。

S3 类型直接填写 Access Key、Secret Key 和可选 Session Token，无需手动编辑配置文件。编辑时密码、Secret Key 和 Session Token 留空保留已保存的值；更换用户名或 Access Key 时必须同时填写对应密码或密钥。已有会话令牌可显式移除。凭据以 0600 权限保存在 `data/identity/storage/<库ID>.json`，不存入平台索引数据库、不返回给浏览器，也不进入配置恢复包。迁移到新机器后需在页面重新填写；删除空录像库时同时删除它的页面凭据。访问页面时使用可信网络或 HTTPS。

WebDAV 使用 HTTP Basic 认证、MKCOL、PUT、MOVE、GET、DELETE 和 Depth 0/1 PROPFIND。默认使用“标准写入”：临时文件上传后 MOVE 改名，再回读进行 SHA-256 校验。不支持 MOVE 的服务可选择“兼容直写”，直接上传到分片的唯一最终路径，再回读校验；只有校验成功才登记索引。本地暂存保留至上传及清单登记完成。失败时清理本次文件；若远端清理失败，用不含密钥的持久上传记录在下次重试时识别并处理。已有不同内容的文件不覆盖，412 冲突不删除对方文件。兼容直写时远端目录可能短暂出现未完成文件，其他程序应以 `.meta.json` 清单和 SHA-256 校验判断完整性。支持原画下载、按需回放缓存、跨库备份、文件批量删除、保留期/配额回收与清单重建。服务必须允许这些方法，且目录列表应返回同一库内的路径。为避免凭据泄漏及操作语义变化，不跟随重定向；填写最终地址。厂商兼容性仍需针对实际服务验证。

OpenList 请填写 `http(s)://服务器:端口/dav/挂载路径`，例如 `http://nas:5244/dav/139`，录像目录填写 `video`，使用专用账号。对上游云盘改名返回错误的挂载，选择“兼容直写”。该挂载的 WebDAV 策略必须设为“本机代理（native_proxy）”，确保 GET 返回文件内容；应用不会跟随 302，以免转发认证信息。

### SMB 共享

在“录像库 → 添加录像库”选择“SMB 共享”，填写服务器（如 `192.168.31.14`，可带端口，默认 445）、共享名（如 `recordings`）、共享内独立录像目录（如 `jianjia/front`）、用户名、密码及可选域。留空目录自动分配 `jianjia/<库ID>`。SMB2/3 由应用直接连接，不需要宿主机挂载、容器 privileged 或 CIFS 工具。目录由检测/写入时创建，共享本身需提前创建并给账号读写权限。检测包含写入、回读校验和删除，检测通过后再用于录像或备份。

SMB 密码使用同一私有凭据文件机制；编辑留空保留，恢复后重新填写。支持录像、跨库备份、原画/缓存回放、重建索引及批量删除。路径拒绝 Windows 保留名、备用数据流、链接及重解析点；对象删除不递归删除目录。配额按本库索引统计，不使用宿主磁盘剩余量判断 SMB 空间。现有“NAS 挂载目录”和外置目录仍使用文件驱动，由宿主机负责挂载，无需在应用填写共享密码。

## 录像、清理与恢复约定

- 库必须是 library_roots 中的独立子目录，不能使用根目录本身，不能使用运行数据库/凭据目录、其子目录或包含运行目录的父目录。
- .jianjia-library.json 是库身份标记；挂载或标记丢失、身份不匹配时停止写入，不自动重建。
- `recordings/<设备名_通道ID>/<YYYY-MM-DD>/<HH>/<YYYYMMDD_HHMMSS-HHMMSS>_<分片ID>.mkv` 为完成的录像（按系统设置时区分目录与命名），旁边 `.meta.json` 包含通道、UTC 范围、编码、尺寸、大小和 SHA-256；兼容旧路径格式的已存录像与重建索引。
- 运行目录的 stage 为待确认归档的唯一副本，cache 为对象读取缓存，exports 为兼容回放/导出，recovery 为恢复包与回滚点。
- cache_bytes 统计上述四个目录。转码期间检查总用量和磁盘余量，超限停止；失败的回放/导出文件会清理。恢复包重试复用已校验的原始快照，上传使用固定任务键，避免重复备份。
- 会话时钟映射与 FFmpeg CSV 持久化。异常退出后，已关闭、可读取的分片重新进入归档；没有可靠结束信息的尾片保留在本机，不展示为正常录像。
- 暂存达到配额会停止录制；唯一暂存副本不参与普通库保留清理。
- 可写录像库达到容量配额或存储卷可用空间不足 128 MB 时，会自动按设置时区清理该库最早那一天的录像（仍保护待完成备份所需的源分片），并清理删空的时间/通道子目录；库文件管理也支持按摄像头与起止时间范围批量清理。标记不会延长保留期。
- 只读库停止对应录制并拒绝新写入和保留清理；库检测不会覆盖检测期间发生的配置修改。队列满后暂存清单会周期性重新入队，不依赖重启。
- 恢复包导入后先检查库和密钥，再手动启用策略。允许目录改变时会标为待关联，可编辑重新指定路径，原身份标记应保留。
- 没有恢复包时仍可扫描已批准的库恢复录像索引；连接设备还需要原配置或恢复包中的源参数。授权密钥须另行提供。
- 使用 SIGINT 或 SIGTERM 安全关闭，尝试封存末片。SIGKILL 后会保留未确认的尾片，不能承诺尾片完整。

## 实际 API

统一前缀 /api/platform/，启用平台时使用本机登录会话并拒绝跨站修改。用户、角色和小米授权详见 [accounts.md](accounts.md)。

| 接口 | 用途 |
| --- | --- |
| GET state | 通道、库、健康、策略、告警、通知和任务 |
| GET segments?channel=&library=&from=&to= | UTC 范围查询，API 最多 10,000 片；后台备份按页完整扫描 |
| PUT channels/{id}/recording | 开关、目标库、连接 |
| POST libraries / PUT libraries/{id} | 创建、编辑库 |
| POST libraries/{id}/check | 实际读写与校验 |
| DELETE libraries/{id} | 移除空闲、非默认、无录像的库 |
| POST jobs | copy、snapshot、reindex、replay、export |
| GET jobs/{id} | 当前任务状态与流式回放 ready 标记；隐藏本地文件路径 |
| GET jobs/{id}/hls/{file} | 已授权任务的 HLS 清单、初始化段和媒体段；生成期间即可读取 |
| POST jobs/{id}/retry | 重试失败或中断任务 |
| GET jobs/{id}/file | 回放、导出、恢复包，支持 Range |
| GET media/{location}/original | 下载已索引副本 |
| POST backup-policies / PUT 或 DELETE backup-policies/{id} | 定期跨库复制 |
| POST bookmarks / DELETE bookmarks/{id} | 时段标记 |
| PUT alerts/{id} | 确认、静默 |
| PUT notifications/{id} | 标为已读 |
| PUT settings | 默认库、时区、静默和恢复通知 |
| POST recovery/preview | multipart file 上传 ZIP |
| POST recovery/apply | 应用预览 ID，返回回滚 ID |

## 检查和已知边界

~~~sh
go test -race ./internal/platform ./cmd/xiaomi-probe ./pkg/xiaomi/...
go vet ./internal/platform
npm --prefix web/platform run build
~~~

S3 实测使用本机 SeaweedFS 4.02 容器，服务只发布 127.0.0.1:19333，没有使用外部对象存储。专项测试需要显式设置：

~~~sh
JIANJIA_TEST_S3=http://127.0.0.1:19333 go test -race -run TestS3RoundTripAndReindex ./internal/platform
~~~

测试凭据为 test-only-access / test-only-secret，测试创建随机桶，结束后清理该桶。只能使用独立的本地测试服务。

这是可运行的本地首版，短时真实多路验证见 local-testing.md。尚未完成设计中的 24 小时持续录像、真实拔盘/磁盘耗尽、断电和外部云厂商兼容矩阵。浏览器能力检测仍需实际解码验证，失败会自动切换兼容流；兼容流生成速度低于播放速度时仍可能缓冲。时间轴按输入媒体时间映射到接收时钟，尚未做长时间 PTS 回绕与摄像头时钟漂移验证。

### 回放模式与缓存

`POST jobs` 的 `kind=replay` 可指定 `playback_mode=native`（视频复制、必要时音频转 AAC）、`stream`（最高 720p H.264/AAC，2 秒 fMP4 HLS 分段）、`compatible`（完整 H.264/AAC MP4）。不传模式沿用完整 MP4，兼容旧客户端。流式模式可传分片内的 `start`，服务端从该位置生成，定位无需等待前面的录像转换。

流式任务仍在 running 时，`ready=true` 表示清单已包含可播放媒体段。清单通过临时文件原子更新，完成后附带 ENDLIST。Safari 优先使用原生 HLS，其余支持 MSE 的浏览器按需加载 hls.js light。完成缓存、排队和运行中的同一用户、来源、模式及开始时间的任务会复用；跨用户不复用任务身份。播放开始后预取相邻分片；兼容模式等当前分片转换完成后预取，避免与首段生成争抢 CPU。

前端显示排队、打开原画、转换进度、耗时和可重试的失败状态。原画解码失败时自动转为兼容流，也提供手动切换入口。清单及每一媒体段均执行登录、任务所有者与通道权限检查，且不进入共享 HTTP 缓存。

站外邮件/微信/Webhook 通知、复杂日历计划和旧版无清单录像时间推断仍待后续实现。账号授权同时支持现有配置文件和本机管理页面。

SMB 集成测试使用隔离 Samba（SMB2/3），只发布 `127.0.0.1:19445`。配置见 `.github/testdata/smb-config.yml`（仅测试凭据），CI 自动启动并执行：

```sh
JIANJIA_TEST_SMB=127.0.0.1:19445 go test -race -run TestSMB ./internal/platform
```
