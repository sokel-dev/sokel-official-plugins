# Google Authorization

Run an independent Google OAuth worker for Sokel business plugins. This worker builds consent URLs, exchanges authorization codes, refreshes access tokens, and revokes grants. Its declared purpose is business authorization.

## Configure the worker

Register a Web application OAuth client in Google Cloud. Register the exact callback URL for the Sokel environment and enable only the Google APIs your business plugins use. In a test project, add the test account to the consent screen test users. [Google OAuth setup](https://developers.google.com/identity/protocols/oauth2/web-server)

Install the worker into a dedicated Sokel NATS access group managed by a trusted administrator. Supply `SOKEL_ENDPOINT`, `SOKEL_TOKEN`, `SOKEL_GOOGLE_AUTH_CLIENT_ID`, `SOKEL_GOOGLE_AUTH_CLIENT_SECRET`, and `SOKEL_GOOGLE_AUTH_REDIRECT_URI` through your deployment environment. The worker needs outbound connectivity to Sokel and `oauth2.googleapis.com`. The browser opens `accounts.google.com` and returns to the registered Sokel callback.

The Sokel administrator can probe the worker through `POST /api/v1/platform/authorization-providers:probe` using the installed plugin ID and its access group ID. The expected provider is `google`, the protocol version is `1`, and `credentials` is `true`. Connecting actual business credentials requires a Sokel version that routes the complete authorization lifecycle to this worker.
