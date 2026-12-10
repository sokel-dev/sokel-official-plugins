# GitHub App Authorization

This independently deployed worker verifies GitHub App authorization for a repository selected in Sokel. Register the App with the callback URL specified by the platform. Install the App on the test repository, complete the user's authorization, and return to Sokel. The App client secret and signing key belong to the worker environment.

The worker verifies that the authenticated GitHub user can administer the selected repository before issuing a repository-limited installation token. Renewal requires the same user, installation, and repository identifiers and rechecks permissions with GitHub. The platform must encrypt the rotating refresh token, bind the selection to its signed callback state, and route only the installation access token to the business plugin.

The worker's operations are internal. The workspace should use a dedicated GitHub App configured with the repository permissions needed by its consumers. The worker is configured by `SOKEL_GITHUB_AUTH_APP_SLUG`, `SOKEL_GITHUB_AUTH_APP_ID`, `SOKEL_GITHUB_AUTH_CLIENT_ID`, `SOKEL_GITHUB_AUTH_CLIENT_SECRET`, `SOKEL_GITHUB_AUTH_PRIVATE_KEY`, and `SOKEL_GITHUB_AUTH_REDIRECT_URI`.
