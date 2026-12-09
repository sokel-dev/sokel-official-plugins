# Google 授权

为 Sokel 业务插件运行独立的 Google OAuth 实例。它生成授权页地址、换取令牌、刷新访问令牌和撤销授权，用途为业务授权。

## 配置授权实例

在 Google Cloud 登记 Web 应用 OAuth 客户端，填写与 Sokel 环境完全一致的回调地址，并启用业务插件需要的 Google API。测试项目需要在同意屏幕中添加测试账号。[Google OAuth 配置指南](https://developers.google.com/identity/protocols/oauth2/web-server)

将实例安装到由受信管理员管理的专用 NATS 接入组。通过部署环境注入 `SOKEL_ENDPOINT`、`SOKEL_TOKEN`、`SOKEL_GOOGLE_AUTH_CLIENT_ID`、`SOKEL_GOOGLE_AUTH_CLIENT_SECRET` 和 `SOKEL_GOOGLE_AUTH_REDIRECT_URI`。实例需要连通 Sokel 和 `oauth2.googleapis.com`。用户浏览器打开 `accounts.google.com`，授权完成后返回登记的 Sokel 回调地址。

管理员可以用 `POST /api/v1/platform/authorization-providers:probe` 和安装后的插件 ID、接入组 ID 检查实例。预期厂商为 `google`、协议版本为 `1`、`credentials` 为 `true`。实际连接业务凭证需要支持完整独立授权流程的 Sokel 版本。
