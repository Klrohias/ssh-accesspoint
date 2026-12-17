# ssh-accesspoint

轻量的专用 SSH 隧道服务器，用于访问 Docker 网络内的 TCP 服务。只需发布 SSH 端口。服务仅接受公钥认证，支持 OpenSSH 的本地转发（`-L`）和动态转发（`-D`），拒绝 Shell、命令执行、SFTP 和远程转发（`-R`）。

## 部署

假设 PostgreSQL 在已有的 Docker 网络 `backend` 中，服务名为 `postgres`。在 Docker 主机上复制配置模板。

```sh
cp config.example.toml config.toml
```

将 `public_key` 替换为客户端公钥文件（如 `~/.ssh/id_ed25519.pub`）的完整一行。每位用户添加一个 `[[users]]`，用户名唯一。容器以 UID 65532 运行，需要能读取配置。修改配置后运行 `docker compose up -d --force-recreate`，以重新挂载文件并断开旧连接。

```sh
docker network ls
DOCKER_NETWORK=backend docker compose up -d --build
docker compose logs tunnel
```

网络名也可以写入项目的 `.env` 文件。首次启动会在命名卷中生成 Ed25519 主机密钥。保留该卷，通过可信渠道核对日志中的 SHA256 指纹后再接受首次连接。

## 连接 PostgreSQL

在客户端运行，替换 SSH 主机名并保持该进程运行。

```sh
ssh -NT -o ExitOnForwardFailure=yes -i ~/.ssh/id_ed25519 -p 2222 \
  -L 127.0.0.1:15432:postgres:5432 alice@docker.example.com
```

另开终端连接，数据库仍使用自己的账号和认证方式。

```sh
psql -h 127.0.0.1 -p 15432 -U postgres
```


## 流量面板

使用同一用户名另开一个终端，或在建立转发时去掉 `-NT` 并加上 `-t`。

```sh
ssh -t -i ~/.ssh/id_ed25519 -p 2222 alice@docker.example.com
```

只读面板每秒刷新，显示当前用户的活跃 TCP 连接数、累计上传和下载量、总流量及上下行速率。单位自动切换（B、KiB、MiB、GiB 等）。上传指客户端发往目标服务的数据，下载方向相反。统计汇总同一账号的所有隧道，只计转发内容，服务重启后清零。

按 `q` 或 Ctrl+C 退出。独立面板退出后，其他 SSH 连接上的隧道继续工作。

## 构建与发布

本地运行 `go test -race ./...` 和 `go build .`。可执行文件默认读取当前目录的 `config.toml` 和 `host_key`，可通过 `-config`、`-host-key` 和 `-listen` 调整。

推送匹配 `v*` 的 Git 标签后，GitHub Actions 运行测试并发布 Linux amd64 和 arm64 镜像。比如 `v1.0.0` 对应 `ghcr.io/klrohias/ssh-accesspoint:v1.0.0`。使用已发布镜像时将 Compose 中的 `build: .` 改为对应的 `image:` 配置。

[MIT License](LICENSE)
