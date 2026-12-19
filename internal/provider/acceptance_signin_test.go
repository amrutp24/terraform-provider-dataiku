package provider

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/amrutp24/terraform-provider-dataiku/internal/dataiku"
)

// testAccIdentityProvider is where the sign-in test finds an OpenID Connect
// identity provider. The defaults are the Keycloak in dev/docker-compose.yml
// and the realm in dev/keycloak/dss-realm.json.
type testAccIdentityProvider struct {
	// issuer is the realm as a browser reaches it, and what the provider
	// puts in the iss claim of its tokens.
	issuer string
	// backchannel is the same realm as DSS reaches it. DSS calls the token
	// endpoint and fetches the signing keys itself, from inside its
	// container, where localhost is not the identity provider.
	backchannel  string
	clientID     string
	clientSecret string
	username     string
	password     string
}

func testAccIdentityProviderFromEnv(t *testing.T) testAccIdentityProvider {
	t.Helper()
	issuer := os.Getenv("DATAIKU_TEST_OIDC_ISSUER")
	if issuer == "" {
		t.Skip("needs an identity provider: set DATAIKU_TEST_OIDC_ISSUER (see dev/README.md)")
	}
	or := func(name, fallback string) string {
		if value := os.Getenv(name); value != "" {
			return value
		}
		return fallback
	}
	return testAccIdentityProvider{
		issuer:       strings.TrimRight(issuer, "/"),
		backchannel:  strings.TrimRight(or("DATAIKU_TEST_OIDC_BACKCHANNEL", issuer), "/"),
		clientID:     or("DATAIKU_TEST_OIDC_CLIENT_ID", "dss"),
		clientSecret: or("DATAIKU_TEST_OIDC_CLIENT_SECRET", "dss-dev-client-secret"),
		username:     or("DATAIKU_TEST_OIDC_USERNAME", "kc_analyst"),
		password:     or("DATAIKU_TEST_OIDC_PASSWORD", "kc-analyst-pw"),
	}
}

// browser is the little of a browser the sign-in needs: it keeps cookies and
// does not follow redirects, so each hop can be looked at.
//
// The standard cookie jar will not do. An identity provider marks its
// cookies Secure, a browser sends those to http://localhost because it
// treats localhost as a secure context, and the standard jar does not.
type browser struct {
	client  *http.Client
	cookies map[string]string
}

func newBrowser() *browser {
	return &browser{
		client: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		cookies: map[string]string{},
	}
}

func (b *browser) do(method, target string, form url.Values) (*http.Response, string, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		return nil, "", err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, value := range b.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	for _, cookie := range resp.Cookies() {
		if cookie.MaxAge < 0 || cookie.Value == "" {
			delete(b.cookies, cookie.Name)
			continue
		}
		b.cookies[cookie.Name] = cookie.Value
	}
	raw, err := io.ReadAll(resp.Body)
	return resp, string(raw), err
}

var loginFormAction = regexp.MustCompile(`<form[^>]*action="([^"]+)"`)

// signInThroughIdentityProvider does what a person does: opens DSS, is sent
// to the identity provider, types a username and password there, and is sent
// back. It returns the DSS login the session ends up with.
//
// The calls to DSS are the ones its own login page makes. They are not part
// of the public API, which has no notion of signing in.
func signInThroughIdentityProvider(dss string, idp testAccIdentityProvider) (string, error) {
	b := newBrowser()

	// DSS builds the address to send the browser to, and remembers a state
	// value it expects to see again.
	resp, body, err := b.do(http.MethodGet, dss+"/dip/api/get-openid-redirect-url?dssUrl="+url.QueryEscape(dss), nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("DSS would not start a sign-in: %d %s", resp.StatusCode, firstLine(body))
	}
	var start struct {
		URL   string `json:"url"`
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(body), &start); err != nil {
		return "", fmt.Errorf("reading where DSS sends the browser: %w", err)
	}
	if !strings.HasPrefix(start.URL, idp.issuer+"/") {
		return "", fmt.Errorf("DSS sends the browser to %s, which is not under the configured issuer %s",
			strings.SplitN(start.URL, "?", 2)[0], idp.issuer)
	}

	// The identity provider's sign-in page.
	resp, body, err = b.do(http.MethodGet, start.URL, nil)
	if err != nil {
		return "", err
	}
	action := loginFormAction.FindStringSubmatch(body)
	if resp.StatusCode != http.StatusOK || action == nil {
		return "", fmt.Errorf("the identity provider showed no sign-in form: %d %s", resp.StatusCode, pageText(body))
	}

	resp, body, err = b.do(http.MethodPost, html.UnescapeString(action[1]), url.Values{
		"username": {idp.username},
		"password": {idp.password},
	})
	if err != nil {
		return "", err
	}
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode != http.StatusFound {
		return "", fmt.Errorf("the identity provider did not accept the sign-in: %d %s", resp.StatusCode, pageText(body))
	}
	if !strings.HasPrefix(back.String(), dss+"/login/openid-redirect-uri/") {
		return "", fmt.Errorf("the identity provider sent the browser to %s%s, not back to DSS", back.Host, back.Path)
	}
	code, state := back.Query().Get("code"), back.Query().Get("state")
	if code == "" {
		return "", fmt.Errorf("the identity provider came back with no code: %s", back.Query().Get("error_description"))
	}
	if state != start.State {
		return "", fmt.Errorf("the state that came back is not the one DSS issued")
	}

	// DSS trades the code for tokens, calling the identity provider itself
	// with the client secret, and checks the token against the signing keys.
	// This is the step a wrong secret, endpoint or issuer fails at.
	resp, body, err = b.do(http.MethodPost, dss+"/dip/api/openid-callback", url.Values{
		"code": {code}, "state": {state}, "dssUrl": {dss},
	})
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("DSS refused the sign-in: %d %s", resp.StatusCode, firstLine(body))
	}

	resp, body, err = b.do(http.MethodGet, dss+"/dip/api/get-configuration", nil)
	if err != nil {
		return "", err
	}
	var session struct {
		LoggedIn bool   `json:"loggedIn"`
		Login    string `json:"login"`
	}
	if err := json.Unmarshal([]byte(body), &session); err != nil {
		return "", fmt.Errorf("reading the session DSS opened: %d %w", resp.StatusCode, err)
	}
	if !session.LoggedIn {
		return "", fmt.Errorf("DSS accepted the sign-in and the browser is still not signed in")
	}
	return session.Login, nil
}

var (
	scriptBlocks = regexp.MustCompile(`(?s)<(script|style).*?</(script|style)>`)
	htmlTags     = regexp.MustCompile(`<[^>]+>`)
	whitespace   = regexp.MustCompile(`\s+`)
)

// pageText is the visible text of an HTML page, cut short, for error messages.
func pageText(page string) string {
	text := whitespace.ReplaceAllString(htmlTags.ReplaceAllString(scriptBlocks.ReplaceAllString(page, " "), " "), " ")
	if len(text) > 300 {
		text = text[:300]
	}
	return strings.TrimSpace(text)
}

func firstLine(body string) string {
	var failure struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(body), &failure) == nil && failure.Message != "" {
		return failure.Message
	}
	if len(body) > 300 {
		body = body[:300]
	}
	return strings.TrimSpace(body)
}

// Every other sign-on test shows that DSS stores what the resource sends.
// This one shows that what it stores works: single sign-on is configured
// through dataiku_sso_settings and nothing else, and then a user signs in
// through the identity provider.
//
// It needs an identity provider, so it runs only when pointed at one.
// dev/README.md has the two commands that start one next to DSS.
func TestAccSSOSettingsSignInThroughAnIdentityProvider(t *testing.T) {
	idp := testAccIdentityProviderFromEnv(t)
	if fake := testAccSetup(t); fake != nil {
		t.Skip("needs a real instance: the fake stores sign-on settings and has no login to sign in to")
	}
	client, original := testAccKeepSignOn(t, dataiku.SignOnSSO)
	dss := strings.TrimRight(os.Getenv("DATAIKU_HOST"), "/")
	profile, _ := testAccUserProfiles(t)

	config := func(clientSecret string) string {
		return fmt.Sprintf(`
# The person signing in has to exist in DSS, under the name the identity
# provider reports for them.
resource "dataiku_user" "signs_in" {
  login        = %[1]q
  display_name = "Signs In"
  password     = "never-used-to-sign-in-1"
  user_profile = %[2]q
}

resource "dataiku_sso_settings" "test" {
  enabled = true

  settings_json = jsonencode({
    protocol = "OPENID"
    openIDParams = {
      clientId              = %[3]q
      issuer                = %[4]q
      authorizationEndpoint = "%[4]s/protocol/openid-connect/auth"
      tokenEndpoint         = "%[5]s/protocol/openid-connect/token"
      jwksUri               = "%[5]s/protocol/openid-connect/certs"
      scope                 = "openid email profile"
      claimKeyIdentifier    = "preferred_username"
    }
  })

  secrets_json = jsonencode({
    openIDParams = { clientSecret = %[6]q }
  })

  depends_on = [dataiku_user.signs_in]
}
`, idp.username, profile, idp.clientID, idp.issuer, idp.backchannel, clientSecret)
	}

	signsIn := func(*terraform.State) error {
		login, err := signInThroughIdentityProvider(dss, idp)
		if err != nil {
			return err
		}
		if login != idp.username {
			return fmt.Errorf("signed in to DSS as %q, want %q", login, idp.username)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkSignOnIs(client, dataiku.SignOnSSO, original),
		Steps: []resource.TestStep{
			{
				Config: config(idp.clientSecret),
				Check:  signsIn,
			},
			{
				// The wrong secret, to show that the one above was doing the
				// work. The person still gets through the identity provider.
				// It is DSS that is turned away when it presents the secret.
				Config: config("not-the-client-secret"),
				Check: func(*terraform.State) error {
					login, err := signInThroughIdentityProvider(dss, idp)
					if err == nil {
						return fmt.Errorf("signed in as %q with the wrong client secret configured", login)
					}
					if !strings.Contains(err.Error(), "DSS refused the sign-in") {
						return fmt.Errorf("the sign-in failed somewhere other than the secret: %w", err)
					}
					return nil
				},
			},
			{
				// And a secret changed through the resource takes effect.
				Config: config(idp.clientSecret),
				Check:  signsIn,
			},
		},
	})
}
