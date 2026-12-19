package dataiku

import "context"

const globalVariablesPath = "/admin/variables/"

// GlobalVariables returns the instance's global variables, the document under
// Administration > Settings > Variables. Every project can read them.
func (c *Client) GlobalVariables(ctx context.Context) (map[string]any, error) {
	out := map[string]any{}
	if err := c.get(ctx, globalVariablesPath, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetGlobalVariables replaces the instance's global variables.
//
// The write is the whole document: DSS keeps nothing that is not in it, so
// there is no way to set one variable without sending the rest. A body that is
// not a JSON object is refused with a 400.
func (c *Client) SetGlobalVariables(ctx context.Context, variables map[string]any) error {
	if variables == nil {
		variables = map[string]any{}
	}
	return c.put(ctx, globalVariablesPath, nil, variables, nil)
}
