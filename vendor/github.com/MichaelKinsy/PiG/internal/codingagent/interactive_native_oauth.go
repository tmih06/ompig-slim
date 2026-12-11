package codingagent

import (
	"context"
	"errors"

	"github.com/MichaelKinsy/PiG/ai"
)

// nativeOAuthLoginProvider adapts a composed provider's OAuth auth method to
// the registered-provider login flow. Native providers such as local harnesses
// are not global OAuth providers, but their auth method already speaks Pi's
// AuthInteraction contract and returns the credential to store.
type nativeOAuthLoginProvider struct {
	id     string
	name   string
	method *ai.OAuthAuth
}

func (p nativeOAuthLoginProvider) ID() string   { return p.id }
func (p nativeOAuthLoginProvider) Name() string { return p.name }
func (p nativeOAuthLoginProvider) UsesCallbackServer() bool {
	return false
}

func (p nativeOAuthLoginProvider) Login(ai.OAuthLoginCallbacks) (ai.OAuthCredentials, error) {
	return ai.OAuthCredentials{}, errors.New("native OAuth login requires an interactive auth context")
}

func (p nativeOAuthLoginProvider) LoginInteraction(ctx context.Context, interaction ai.AuthInteraction, options ai.LoginOptions) (ai.OAuthCredentials, error) {
	credential, err := p.method.Login(ctx, interaction, options)
	if err != nil {
		return ai.OAuthCredentials{}, err
	}
	return credential.OAuthCredentials(), nil
}

func (p nativeOAuthLoginProvider) RefreshToken(credentials ai.OAuthCredentials) (ai.OAuthCredentials, error) {
	return credentials, nil
}

func (p nativeOAuthLoginProvider) GetAPIKey(ai.OAuthCredentials) string { return "" }
