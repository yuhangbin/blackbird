# 在 Mac 上安装 Blackbird

## 使用分发包

分发包适用于 macOS 13 及以上的 Apple 芯片 Mac。使用安装包无需 Go、Xcode 或开发者证书。

1. 升级前先关闭系统代理与 TUN，在旧版「辅助服务」中卸载服务并完全退出。旧版没有入口时，请按下方升级说明注销旧服务。
2. 打开 DMG，将 Blackbird 拖到「应用程序」后推出镜像。拿到 ZIP 时，将解压后的 Blackbird.app 移入「应用程序」。
3. 从「应用程序」启动，点击菜单栏的低音谱号。打开「辅助服务 → 安装或授权」，根据系统提示批准，再用「检查状态」确认 XPC 正常。内测版会打开系统终端请求管理员授权。
4. 用「打开终端控制台」添加订阅，连接节点或切换到直连并启动监听，之后可在菜单栏开启系统代理或 TUN。

文件名含 `beta` 的内测 DMG 未经 Apple 公证，可能被 Gatekeeper 拦截。仅在来源可信且已核对校验值时，按 [Apple 的安全提示](https://support.apple.com/zh-cn/102445) 处理。正式发布与验收见[构建分发包](distribution/README.md)。

## 从源码安装

需要 macOS 13 或更新版本、Go（版本见 `go.mod`）和 Xcode Command Line Tools。请使用当前登录的管理员账户在项目根目录运行命令。

## 没有 Apple 开发者证书

1. 如果已有旧版，先断开系统代理和 TUN，在菜单栏彻底退出，或用旧版终端程序执行 `blackbird stop`。只按 `q` 会保留旧的后台进程。
2. 如果旧版注册过 Helper，用旧版执行 `blackbird helper uninstall`。如果 `/Applications/Blackbird.app` 已存在，先把它移到别处留作备份。安装脚本会保留与新构建不同的应用。
3. 在目标 Mac 上解压可信源码，进入项目根目录，执行以下命令。不要给整个安装脚本加 `sudo`。

```sh
./macos/install.sh --local
./bin/blackbird helper status
```

脚本会从源码构建，安装到 `/Applications/Blackbird.app`，并在终端通过 `sudo` 请求管理员授权。如果 Codex 所在的终端无法交互，应用复制完成后，在系统「终端」中运行 `/Applications/Blackbird.app/Contents/MacOS/blackbird helper install`。如果系统要求批准后台运行，在「系统设置 → 通用 → 登录项与扩展」批准后重新检查状态。

看到「Helper 已启用 · XPC 正常 · 支持系统代理和 TUN」后，打开应用或运行 `./bin/blackbird`。连接节点或启动直连监听后，可分别打开系统代理和 TUN 验证，再运行 `./bin/blackbird status` 查看状态。仅需系统代理时，也可以使用 macOS 单次授权。

### 升级或卸载

先断开代理和 TUN 并彻底退出，再使用已安装的程序注销服务。完成后可移走旧版应用，重新安装或结束卸载。保留个人配置。

```sh
/Applications/Blackbird.app/Contents/MacOS/blackbird helper uninstall
```

本机构建用临时签名将主程序和 Helper 的代码签名哈希（CDHash）配对。后台服务只接受匹配的客户端，且要求调用者是当前登录的控制台管理员。安装时将校验后的 Helper 和服务配置分别写到 `/Library/PrivilegedHelperTools/io.blackbirdproxy.Blackbird.ProxyHelper` 和 `/Library/LaunchDaemons/io.blackbirdproxy.Blackbird.ProxyHelper.plist`，由系统按需启动。程序变更后需重新配对，升级前请先注销旧版。该方式仅供从可信源码在本机安装。

## 已有 Apple 签名身份

```sh
./macos/build.sh
./macos/install.sh
```

默认选择唯一的 Apple Development 身份，也可用 `SIGN_IDENTITY` 指定 Apple 签名身份。此版本使用 SMAppService 注册，主程序和 Helper 校验对方的 Apple 团队与标识符。没有 Apple Development 身份时，构建脚本会生成本机临时签名版本，安装请使用上面的 `--local` 命令。

`./macos/build.sh --local` 只把项目内启动器指向 `bin/Blackbird.app`，不会安装应用或注册 Helper。运行 `./macos/tests/local.sh` 可在临时目录验证本机构建、XPC 签名和模拟安装流程，无需管理员权限。
