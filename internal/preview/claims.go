package preview

import (
	"errors"
	"fmt"

	"github.com/golang-jwt/jwt/v5"
)

// Claims is the problemJWT the gateway signs for a preview: the registered
// aud, sub and iat plus the renderer's problem claims and the preview id. It
// carries no exp and no JWTanswerURL. Aud is a single string, which shadows the
// embedded list form for encoding and decoding.
type Claims struct {
	jwt.RegisteredClaims
	Aud           string `json:"aud"`
	ProblemSource string `json:"problemSource"`
	ProblemSeed   int    `json:"problemSeed"`
	IsInstructor  int    `json:"isInstructor"`
	OutputFormat  string `json:"outputFormat"`
	Preview       string `json:"preview"`
}

// GetAudience reports Aud to the validator.
func (c Claims) GetAudience() (jwt.ClaimStrings, error) { return jwt.ClaimStrings{c.Aud}, nil }

// Sign returns the HS256 token for p.
func (s *Service) Sign(p Preview) (string, error) {
	c := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:  fmt.Sprintf("%s%d", subjectPrefix, p.GitHubID),
			IssuedAt: jwt.NewNumericDate(s.Now()),
		},
		Aud:           s.PublicURL,
		ProblemSource: p.Source,
		ProblemSeed:   p.Seed,
		IsInstructor:  instructorFlag,
		OutputFormat:  defaultOutFmt,
		Preview:       p.ID,
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(s.Secret)
}

// Verify checks token's HS256 signature under the shared secret and its aud
// against PUBLIC_URL, and returns its claims.
func (s *Service) Verify(token string) (*Claims, error) {
	c := &Claims{}
	_, err := jwt.ParseWithClaims(token, c, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok || t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, errors.New("unexpected signing method")
		}
		return s.Secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithAudience(s.PublicURL))
	if err != nil {
		return nil, err
	}
	return c, nil
}
