package authclient

import "context"

// RequestSecretsJSON uses the selected management account; values are never logged.
func (c *Client) RequestSecretsJSON(ctx context.Context, method, path string, body any, credential Credential, result any) error {
	_, err := c.WithCredential(credential).DoJSON(ctx, method, path, body, nil, result)
	return err
}
