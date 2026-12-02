// Package deps pins the modules the gateway's packages build on, so go.mod and
// go.sum carry them before any package imports them.
package deps

import (
	_ "github.com/golang-jwt/jwt/v5"
)
