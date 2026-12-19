package dataiku

import (
	"context"
	"encoding/json"
)

// SignOnSettingsKind names one of the three documents under
// Administration > Settings > User login and provisioning.
type SignOnSettingsKind string

const (
	// SignOnSSO is single sign-on: SAML, OpenID Connect or SPNEGO.
	SignOnSSO SignOnSettingsKind = "sso"
	// SignOnLDAP is authentication and user provisioning from an LDAP
	// directory.
	SignOnLDAP SignOnSettingsKind = "ldap"
	// SignOnAzureAD is user provisioning from Microsoft Entra ID, which DSS
	// still calls Azure AD.
	SignOnAzureAD SignOnSettingsKind = "azure-ad"
)

func (k SignOnSettingsKind) path() string {
	return "/admin/iam/" + string(k) + "-settings"
}

// SignOnSettings returns one of the sign-on documents.
//
// Secrets in it are not readable. DSS answers with an encrypted form that
// starts "e:AE" and differs every time the same secret is written, so the
// value cannot be compared with anything. It can be sent back as it is: DSS
// recognises its own encrypted form and keeps the secret.
func (c *Client) SignOnSettings(ctx context.Context, kind SignOnSettingsKind) (map[string]any, error) {
	out := map[string]any{}
	if err := c.get(ctx, kind.path(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateSignOnSettings read-modify-writes one of the sign-on documents and
// returns it as it was before the change.
//
// The write has to be the whole document. A PUT that carries only some of the
// fields resets every other one to its default, including the identity
// provider's endpoints and the client secret.
//
// It holds the general settings lock, because these documents are also part of
// the general settings: a PUT of /admin/general-settings writes ssoSettings,
// ldapSettings and azureADSettings along with everything else. Without the
// lock, a container setting applied in the same run could read the general
// settings before this write and put the old sign-on document back after it.
func (c *Client) UpdateSignOnSettings(ctx context.Context, kind SignOnSettingsKind, mutate func(map[string]any) error) (map[string]any, error) {
	generalSettingsMu.Lock()
	defer generalSettingsMu.Unlock()

	current, err := c.SignOnSettings(ctx, kind)
	if err != nil {
		return nil, err
	}
	before, err := deepCopyDocument(current)
	if err != nil {
		return nil, err
	}
	if err := mutate(current); err != nil {
		return nil, err
	}
	if err := c.put(ctx, kind.path(), nil, current, nil); err != nil {
		return nil, err
	}
	return before, nil
}

// ReplaceSignOnSettings writes a whole sign-on document, as read earlier from
// the same instance. It is how a failed change is undone.
func (c *Client) ReplaceSignOnSettings(ctx context.Context, kind SignOnSettingsKind, document map[string]any) error {
	generalSettingsMu.Lock()
	defer generalSettingsMu.Unlock()
	return c.put(ctx, kind.path(), nil, document, nil)
}

// deepCopyDocument copies a decoded JSON document, so that a caller can keep
// what an instance held while another copy is edited.
func deepCopyDocument(document map[string]any) (map[string]any, error) {
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil, err
	}
	return out, nil
}
