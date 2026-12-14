# Blackbird 的 Apple 芯片分发包

目标为 macOS 13 及以上、arm64。所有命令均在仓库根目录运行，产物放在 `bin/distribution/`。打包不替换开发机正在使用的应用、启动器或 Helper。版本号和构建号取自 `macos/Info.plist`。提交新构建前更新构建号，保留已提交的归档以便导出。

## 使用 Xcode 云签名和公证

构建机需要 Go、完整 Xcode、有效的 Apple Development 身份，以及在 Xcode 中登录并有权使用 Developer ID 的会员团队。多个开发身份时，用 `SIGN_IDENTITY` 传入目标身份的 SHA-1。无需导出私钥。

1. 运行 `./macos/release.sh --archive` 生成开发归档。它可以在 Xcode Organizer 中打开，不能直接发给用户。
2. 核实团队与归档。运行 `./macos/release.sh --submit` 会允许 Xcode 管理签名所需资源、使用 Developer ID 签名，并向 Apple 提交公证。此操作不发布到 App Store。
3. 公证通过后运行 `./macos/release.sh --export`。导出时检查主程序和 Helper 的 Developer ID、团队、时间戳和运行时保护，并验证 App 公证票据及 Gatekeeper。重新解压验证后，交付 ZIP 和同名 SHA-256 文件。

也可以在 Organizer 中选择归档，使用 Direct Distribution 流程。若账户需要重新认证，请在 Xcode 的 Settings → Apple Accounts 中完成。

## 本地 Developer ID 签名的正式 DMG

需要本机钥匙串中的 Developer ID Application 证书及对应私钥，以及预先存入钥匙串的 notarytool 凭据。用 `xcrun notarytool store-credentials blackbird` 交互配置。不要将密码、私钥或 API 密钥写入仓库。

仅在生成 DMG 时需额外安装打包工具。使用独立环境，避免改动系统 Python。

```sh
python3 -m venv bin/dmg-tools
bin/dmg-tools/bin/python -m pip install -r macos/distribution/requirements.txt
export PATH="$PWD/bin/dmg-tools/bin:$PATH"
NOTARY_PROFILE=blackbird ./macos/release.sh --developer-id
```

先验证、提交并装订 App 公证票据，再签名、公证并装订 DMG。脚本只在 Gatekeeper、磁盘校验和只读挂载检查都通过后输出正式包。缺少分发身份时，脚本退出，不生成替代包。

## 内测 DMG

使用上述打包环境运行 `./macos/release.sh --beta`。文件名带 `beta`，此版本为临时签名，未经 Apple 公证。只向可信测试人员提供，并通过独立的可信渠道核对 SHA-256。Gatekeeper 可能阻止启动。不要关闭系统保护。正式发布请使用前两种流程。

## 验收与升级

- 在不同的 Apple 芯片 Mac 上核对下载文件和校验值，检查从 Finder 打开、菜单栏图标、版本和终端控制台。
- 在「辅助服务」中安装、授权并检查状态。正式包使用系统后台服务授权，内测包打开终端请求管理员授权。
- 启动直连监听或连接节点，分别启用和关闭系统代理、TUN，验证代理恢复、路由恢复及断开后的网络可用性。
- 替换旧版前关闭系统代理与 TUN，从旧版「辅助服务」卸载 Helper，再完全退出。旧版没有菜单时使用其命令行。安装新版后重新授权，确认个人配置保留。

参考 [Apple Developer ID](https://developer.apple.com/help/account/certificates/create-developer-id-certificates/)、[云托管证书](https://developer.apple.com/help/account/certificates/cloud-managed-certificates/) 和 [公证流程](https://developer.apple.com/documentation/security/customizing-the-notarization-workflow)。
