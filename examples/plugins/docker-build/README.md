# docker-build 示例插件

Deploy Toolkit 插件市场的示例 `step` 插件：在部署流水线 BUILD 阶段之后调用本机 Docker（BuildKit）构建镜像，可选推送，并把完整镜像引用通过 `outputs.image` 交给后续步骤。

## 输入参数（inputs）

| 参数 | 类型 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- | --- |
| `image` | string | 是 | — | 镜像名称（不含 tag），如 `registry.example.com/cmdb` |
| `dockerfile` | string | 否 | `Dockerfile` | Dockerfile 路径（相对项目目录） |
| `tag` | string | 否 | `latest` | 镜像标签 |
| `push` | boolean | 否 | `false` | 构建完成后是否 `docker push`（需本机已 `docker login`） |
| `build_args` | object | 否 | — | 传给 `docker build --build-arg` 的键值对 |

## 输出（outputs）

- `image`：完整镜像引用 `<image>:<tag>`

## 权限

- `exec`：执行本机 `docker` 命令
- `network`：推送镜像时访问镜像仓库网络

权限为告知级（非沙箱），插件进程以当前用户身份运行。

## 构建与打包

```bash
cd examples/plugins/docker-build
go build -o bin/docker-build .            # Windows：go build -o bin/docker-build.exe .
dtk plugin pack --dir .
dtk plugin install --local dist/docker-build-1.2.0.tar.gz
```

在配置详情的「插件步骤」中添加 `docker-build`，参数示例：

```json
{"image":"registry.example.com/cmdb","tag":"1.4.2","dockerfile":"Dockerfile"}
```

执行日志前缀为 `[PLUGIN]`，完成后输出 `[PLUGIN] 输出: image=registry.example.com/cmdb:1.4.2`。