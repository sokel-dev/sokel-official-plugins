# Google 授权

为 Sokel 运行独立的 Google 授权实例。它验证 Google 登录身份，也为业务插件处理授权同意、换码、刷新和撤销授权。

## 配置授权实例

在 Google Cloud 登记 Web 应用 OAuth 客户端，填写与 Sokel 环境完全一致的回调地址，并启用业务插件需要的 Google API。测试项目需要在同意屏幕中添加测试账号。[Google OAuth 配置指南](https://developers.google.com/identity/protocols/oauth2/web-server)

将实例安装到由受信管理员管理的专用 NATS 接入组。通过部署环境注入 `SOKEL_ENDPOINT`、`SOKEL_TOKEN`、`SOKEL_GOOGLE_AUTH_CLIENT_ID`、`SOKEL_GOOGLE_AUTH_CLIENT_SECRET` 和 `SOKEL_GOOGLE_AUTH_REDIRECT_URI`。实例需要连通 Sokel 和 `oauth2.googleapis.com`。用户浏览器打开 `accounts.google.com`，授权完成后返回登记的 Sokel 回调地址。

管理员可以用 `POST /api/v1/platform/authorization-providers:probe` 和安装后的插件 ID、接入组 ID 检查实例。预期厂商为 `google`、协议版本为 `1`、`credentials` 和 `login` 都为 `true`。

在已支持独立 OAuth 的 Sokel 版本中，为登记的 Google 客户端启用业务凭证授权。将 `config.authorization_workspace`、`config.authorization_plugin`、`config.authorization_group` 设为试点工作空间、选定的授权插件和接入组 ID。平台和授权实例填写相同的客户端 ID 与回调地址。授权实例在处理请求前核对这组配置的 SHA-256 指纹。

在 Sokel 凭证页发起 Google 业务授权。断开授权使用 `POST /api/v1/credentials/{id}/auth/disconnect`。上游撤销失败时，Sokel 会先停用本地访问，并允许重试。Google 撤销会影响该用户授予此 Cloud 项目的权限，试点请使用独立测试项目。

## 平台登录

为 Google 连接的登录用途单独选择接入组。授权实例还需访问 `www.googleapis.com`，以验证 Google 身份令牌的签名。实例校验签发者、客户端、有效期、单次登录标记和配置的 Workspace 域，只返回身份声明。此方式要求已验证的 Gmail 或 Google Workspace 邮箱。Sokel 根据平台策略匹配或创建账号并签发会话。
