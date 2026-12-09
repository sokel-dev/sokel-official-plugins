# Google Authorization

Run an independent Google authorization worker for Sokel. It verifies Google sign-ins and handles consent, token exchange, refresh and revocation for business plugins.

## Configure the worker

Register a Web application OAuth client in Google Cloud. Register the exact callback URL for the Sokel environment and enable only the Google APIs your business plugins use. In a test project, add the test account to the consent screen test users. [Google OAuth setup](https://developers.google.com/identity/protocols/oauth2/web-server)

Install the worker into a dedicated Sokel NATS access group managed by a trusted administrator. Supply `SOKEL_ENDPOINT`, `SOKEL_TOKEN`, `SOKEL_GOOGLE_AUTH_CLIENT_ID`, `SOKEL_GOOGLE_AUTH_CLIENT_SECRET`, and `SOKEL_GOOGLE_AUTH_REDIRECT_URI` through your deployment environment. The worker needs outbound connectivity to Sokel and `oauth2.googleapis.com`. The browser opens `accounts.google.com` and returns to the registered Sokel callback.

The Sokel administrator can probe the worker through `POST /api/v1/platform/authorization-providers:probe` using the installed plugin ID and its access group ID. The expected provider is `google`, the protocol version is `1`, and both `credentials` and `login` are `true`.

On a Sokel version with independent OAuth support, enable credential authorization on the registered Google client. Set `config.authorization_workspace`, `config.authorization_plugin`, and `config.authorization_group` to the pilot workspace and the selected worker's plugin and access group IDs. Keep the same client ID and callback URL on the platform and the worker. The worker compares their SHA-256 fingerprint before it processes an authorization request.

Authorize a Google business credential from its Sokel credential page. To disconnect, call `POST /api/v1/credentials/{id}/auth/disconnect`. Sokel disables local access while any failed upstream revocation remains available for retry. Google revocation affects permissions granted by that user to the Cloud project. Use a separate test project for the pilot.

## Platform sign-in

Select the worker separately for the Google connection's sign-in purpose. The worker also needs outbound access to `www.googleapis.com` to verify Google's ID token signature. It checks the issuer, audience, expiry, nonce and configured Workspace domain and returns only the identity claims. The Google sign-in route requires a verified Gmail or Google Workspace address. Sokel applies account matching and provisioning rules and issues the platform session.
