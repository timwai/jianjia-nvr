# 见家 NVR Docker 镜像

镜像为 `ghcr.io/timwai/jianjia-nvr:latest`，支持 `linux/amd64` 和 `linux/arm64`。`main` 指向同一稳定构建，`sha-<12位提交>` 固定到对应提交。发布流程保留仓库和包的现有可见性：公开镜像可匿名拉取；私有镜像需使用具备 `read:packages` 权限的 GitHub 凭据通过 `docker login ghcr.io` 登录。

## 启动

~~~sh
docker pull ghcr.io/timwai/jianjia-nvr:latest
docker run -d --name jianjia-nvr --restart unless-stopped \
  -p 127.0.0.1:11984:11984 \
  -v jianjia-config:/config \
  -v jianjia-data:/data \
  ghcr.io/timwai/jianjia-nvr:latest
~~~

首次启动自动生成 `/config/jianjia-nvr.yaml`，仅包含空的设备/账号配置和平台默认值；现有配置不会覆盖。`/data` 保存录像、暂存、SQLite 索引和身份数据库。升级镜像时保留这两个卷。

Docker bridge 模式的浏览器连接不属于容器回环连接，因此从容器内部创建首位管理员：

~~~sh
docker exec -it jianjia-nvr jianjia-init
~~~

依次输入用户名、显示名称和密码；密码输入隐藏，不存在默认密码。初始化工具只调用已有回环接口，已存在管理员时拒绝重复初始化。然后打开 `http://127.0.0.1:11984/platform/` 登录，原有账号和录像功能与本机版本一致。自动化环境可通过 `jianjia-init --stdin` 从标准输入提供三行，避免把密码放入命令参数或环境变量。

镜像默认不向容器外开放 RTSP。浏览器播放优先使用同一 HTTP 端口的 MSE。需要 WebRTC 直连时，可额外映射 11555 的 TCP/UDP，并根据实际网络配置候选地址。局域网摄像头访问受 Docker 网络影响；Linux 上可选择 host 模式，同时按实际需求修改 API 监听地址。容器模式不会自动挂载或配置 NAS。

## 发布与校验

从 GitHub Actions 手动运行 `Jianjia NVR Image`，分支选择 `main`；也可执行：

~~~sh
gh workflow run jianjia-image.yml -R timwai/jianjia-nvr --ref main
~~~

流程构建 Vue 生产资源和 Go 二进制，打包 FFmpeg、FFprobe、CA 证书和时区数据。构建上下文采用允许列表，只包含程序源码与公开镜像配置，真实配置、日志、录像、身份数据、`.git` 和本地测试目录不会进入镜像。

候选镜像先使用独立构建标签上传；两个架构都验证前端、FFmpeg H.264 编码器、未登录保护、管理员初始化和数据库权限，且对应提交的源码 CI 成功后，才更新 `latest`、`main` 和提交标签。若构建期间 main 已变化，则拒绝更新稳定标签。构建摘要、来源提交和平台列表记录在 Actions 运行结果及 OCI 标签中。

本地复现：

~~~sh
docker buildx build --load --platform linux/arm64 \
  --build-arg VCS_REF="$(git rev-parse HEAD)" \
  -f docker/jianjia.Dockerfile -t jianjia-nvr:local .
sh docker/smoke-jianjia.sh jianjia-nvr:local linux/arm64
~~~
