# Huncrow 发布手册

## 配置签名凭据

在 GitHub 仓库的 **Settings → Secrets and variables → Actions → Repository secrets** 配置六项凭据，密钥、证书和导出密码只存入 Secrets

| Secret | 值 |
| --- | --- |
| `MACOS_CERTIFICATE_P12_BASE64` | 从 macOS「钥匙串访问」导出的 Developer ID Application 证书和私钥，将整个 `.p12` 编码为 Base64 |
| `MACOS_CERTIFICATE_PASSWORD` | 导出 `.p12` 时设置的密码 |
| `APPLE_API_KEY_P8` | 将 App Store Connect 团队 API 密钥的整个 `.p8` 文件编码为 Base64，原文件包含头尾和换行 |
| `APPLE_API_KEY_ID` | 与 `.p8` 配对的 Key ID |
| `APPLE_API_ISSUER_ID` | 同一团队 API 页面里的 Issuer ID，格式为 UUID |
| `MYGO_UPDATER_PRIVATE_KEY` | 与 `mygo.json` 中 `updates.publicKey` 配对的 `mygo-update.key` 原文 |
| `SCOOP_BUCKET_TOKEN`（可选） | 仅授权 `Licoy/scoop-bucket` 仓库 `Actions: Read and write` 的 Fine-grained PAT，用于在正式发布后立即触发 `excavator.yml` 同步 Scoop 清单；未配置时发版照常完成，由 `scoop-bucket` 每 4 小时定时同步兜底 |

从 **Users and Access → Integrations → App Store Connect API → Team Keys** 创建团队密钥，为其授予提交公证的权限，下载 `.p8` 时一并保存 Key ID 和 Issuer ID，个人 API 密钥无法用于此公证流程。[Apple 团队 API 密钥文档](https://developer.apple.com/documentation/AppStoreConnectAPI/creating-api-keys-for-app-store-connect-api)

提前检查 Developer ID Application 证书的有效期，到期或吊销前更新 `.p12` 和对应密码，Apple API 密钥被轮换时一并更新对应的三个 Secret。[Apple Developer ID 证书文档](https://developer.apple.com/help/account/certificates/create-developer-id-certificates)

在仓库根目录执行下列命令，先将示例路径换为本地受保护文件的路径，密码、Key ID 与 Issuer ID 可直接在 GitHub 页面录入

```sh
base64 < /path/to/DeveloperIDApplication.p12 | tr -d '\r\n' | gh secret set MACOS_CERTIFICATE_P12_BASE64
base64 < /path/to/AuthKey_KEY_ID.p8 | tr -d '\r\n' | gh secret set APPLE_API_KEY_P8
gh secret set MYGO_UPDATER_PRIVATE_KEY < /path/to/mygo-update.key
```

上传更新私钥前，确认配套 `mygo-update.pub` 内容与 `jq -r '.updates.publicKey' mygo.json` 一致，MyGo 构建也会拒绝不匹配的密钥，妥善保管现有密钥，因为已安装的版本依赖这对密钥中的公钥验证更新，首次建立更新渠道时可用 `go tool mygo keygen -o /path/to/secure-key-dir` 生成密钥对

## 演练与发布

1. 在 `main` 合入待发布改动，确认对应提交的完整 CI 通过
2. 工作流出现在默认分支后，执行 `gh workflow run release.yml` 发起 dry run，演练使用六项签名凭据，会实际签名和提交 Apple 公证，跳过标签 CI 门禁，成功后在 Actions 下载 `release-v<version>-dry-run`，其中 `dist/` 包含产物和 `SHA256SUMS`，同级 `release-notes.md` 提供预览，下载链接指向拟发布标签，正式发布后才对应 Release 资产
3. 正式发布时在已同步的 `main` 执行 `./bump.sh -v x.y.z -p`，把 `x.y.z` 换成实际版本，脚本提交 `mygo.json` 并创建同版本标签，再推送分支和标签，省略 `-p` 时只做本地提交和打标签，运行前先处理 `mygo.json` 的暂存或未暂存改动，其他文件的改动和暂存状态会保留
4. 稳定标签触发 `CI` 和 `Release`，发布工作流等待同一标签及提交的 CI 结果，标签 CI 沿首父提交链检查至多 20 个提交（含自身），若差异仅涉及版本号或文档，可复用候选提交在 `main` 上通过的完整 CI
5. 确认 Release 获得 latest 标记，下载后在资产所在目录用 `sha256sum -c SHA256SUMS` 校验，macOS 可用 `shasum -a 256 -c SHA256SUMS`

发布说明包括上一个可达稳定标签以来的改动，首次发布覆盖完整历史，跳过版本提交和常规合并提交，演练显示自上个稳定标签以后的改动，无可列出的提交时使用通用说明

`v<version>-beta-<yyyymmddhhmmss>` 测试标签只触发 CI，版本基准与 `mygo.json` 一致，时间戳使用 2020–2099 年间的有效 UTC 时间，CI 仅在 runner 中移除 `updates` 配置并为 macOS 设置时间戳构建号，因此 beta 产物不接入稳定更新渠道

每种系统分别构建 amd64 与 arm64，生成 macOS DMG、Windows 安装器和便携 ZIP、Linux DEB 和 RPM，以及六组签名更新归档和清单，`install.sh` 取自 Linux amd64 产物并按设备架构选包，Windows 便携包解压后运行 `Huncrow.exe`

macOS runner 使用临时钥匙串，MyGo 签署 App 和 DMG，等待 Apple 公证并装订票据，两种架构均验证签名、公证票据和 Gatekeeper，钥匙串和凭据由清理步骤移除

任一构建或 CI 失败时先查看失败日志，若标签 CI 失败，先重跑 CI 的失败任务，待通过后再重跑 Release 的失败任务，Release 可以重建自己留下的草稿，已发布版本和其他来源的草稿会阻止发布

## 更新渠道

本流程生成 MyGo 可读取的 `update-<os>-<arch>.json`，每个清单带有当前版本的发布说明和更新归档签名，应用菜单中的「检查更新」仍待接入 MyGo updater

当前配置指向本仓库的 `releases/latest/download/`，私有仓库的 Release 需要登录，应用无法匿名读取，要向安装后的应用提供更新，需将对应资产发布到公开的 Releases 仓库并设置 `updates.github`，或改用提供资产的 HTTPS 目录并设置 `updates.url`，切换渠道时需重新构建，使应用和清单指向实际的更新地址

差分包只在 MyGo 能读取旧归档、旧归档验签成功且差分包更小时生成，私有 Release 资产可能导致当前构建仅有完整归档

## 本地验证

```sh
bash .github/macos-release-test.sh
python3 .github/windows-portable-test.py
python3 .github/bump-test.py
actionlint .github/workflows/ci.yml .github/workflows/release.yml
```

本地检查覆盖签名脚本失败路径、产物筛选和版本提交，可在配置凭据后通过 dry run 验证真实签名、公证和构建
