package authclient

import "context"

// RequestFunctionJSON retains the account selected before resolving a function.
func (c *Client) RequestFunctionJSON(ctx context.Context, method, path string, body any, credential Credential, result any) error {
	_, err := c.WithCredential(credential).DoJSON(ctx, method, path, body, nil, result)
	return err
}
