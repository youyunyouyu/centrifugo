package confighelpers

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/centrifugal/centrifugo/v6/internal/configtypes"
	"github.com/centrifugal/centrifugo/v6/internal/jwtverify"

	"github.com/cristalhq/jwt/v5"
	"github.com/tidwall/sjson"
)

// GenerateConnectionToken signs a Centrifugo Connection JWT for the given
// user using the configured client token verification key. Only HMAC-signed
// tokens can be generated here (RSA/ECDSA/JWKS keys require external tooling).
//
// ttlSeconds controls exp; pass -1 for no expiration.
// channels is optional – if provided, those channels are embedded in the
// connection token's "channels" claim so the client is pre-authorized to
// subscribe to them without a separate Subscription Token.
// info is an optional arbitrary JSON blob to attach to the connection.
func GenerateConnectionToken(
	tokenConf configtypes.Token,
	user string,
	ttlSeconds int64,
	channels []string,
	info json.RawMessage,
) (string, error) {
	if tokenConf.HMACSecretKey == "" {
		return "", fmt.Errorf(
			"cannot generate connection token: client_token.hmac_secret_key is empty " +
				"(RSA/ECDSA/JWKS signing is not supported here)",
		)
	}

	signer, err := jwt.NewSignerHS(jwt.HS256, []byte(tokenConf.HMACSecretKey))
	if err != nil {
		return "", fmt.Errorf("error creating HMAC signer: %w", err)
	}

	builder := jwt.NewBuilder(signer)

	claims := jwtverify.ConnectTokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt: jwt.NewNumericDate(time.Now()),
			Subject:  user,
		},
		Channels: channels,
		Info:     info,
	}

	if ttlSeconds > 0 {
		claims.ExpiresAt = jwt.NewNumericDate(
			time.Now().Add(time.Duration(ttlSeconds) * time.Second),
		)
	}

	encodedClaims, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("error marshaling claims: %w", err)
	}

	if tokenConf.UserIDClaim != "" {
		encodedClaims, err = sjson.SetBytes(encodedClaims, tokenConf.UserIDClaim, user)
		if err != nil {
			return "", fmt.Errorf("error setting user_id claim %q: %w", tokenConf.UserIDClaim, err)
		}
	}

	token, err := builder.Build(encodedClaims)
	if err != nil {
		return "", fmt.Errorf("error building token: %w", err)
	}

	return token.String(), nil
}
