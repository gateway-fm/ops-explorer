// Package authv2test provides synthetic assertions for tests of V2 consumers.
package authv2test

import (
	"encoding/base64"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/golang-jwt/jwt/v5"
)

func Key(fill byte) *mldsa65.PrivateKey {
	var seed [mldsa65.SeedSize]byte
	for i := range seed {
		seed[i] = fill
	}
	_, private := mldsa65.NewKeyFromSeed(&seed)
	return private
}

func Token(claims jwt.Claims, kid string, private *mldsa65.PrivateKey) (string, error) {
	token := &jwt.Token{Claims: claims, Header: map[string]any{"alg": "ML-DSA-65", "typ": "ops-access+jwt", "kid": kid}}
	encoded, err := token.SigningString()
	if err != nil {
		return "", err
	}
	var signature [mldsa65.SignatureSize]byte
	if err = mldsa65.SignTo(private, []byte(encoded), nil, false, signature[:]); err != nil {
		return "", err
	}
	return encoded + "." + base64.RawURLEncoding.EncodeToString(signature[:]), nil
}
