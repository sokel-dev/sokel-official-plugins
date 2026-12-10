# GitHub App 授权

独立部署此授权实例，为 Sokel 的 GitHub 业务插件连接单个 GitHub.com 仓库。创建所需权限最小的 GitHub App，并登记 Sokel 提供的回调地址。先把 App 安装到选定仓库，再由该仓库的管理员在浏览器完成授权。

实例校验 GitHub 用户、App 安装和仓库，签发仅限该仓库的短期安装令牌。续期时会重新校验仓库权限与三个标识。Sokel 加密保存轮换的刷新令牌、验证回调状态，并且只把短期安装令牌交给 GitHub 业务插件。

将实例接入管理员管理的专用接入组。通过部署环境配置 `SOKEL_GITHUB_AUTH_APP_SLUG`、`SOKEL_GITHUB_AUTH_APP_ID`、`SOKEL_GITHUB_AUTH_CLIENT_ID`、`SOKEL_GITHUB_AUTH_CLIENT_SECRET`、`SOKEL_GITHUB_AUTH_PRIVATE_KEY` 和 `SOKEL_GITHUB_AUTH_REDIRECT_URI`。客户端密钥和私钥保存在授权实例所在环境。
