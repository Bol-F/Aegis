// Package testdata is compiled if somebody imports it by its path.
package testdata

import "net/http"

func init() { _, _ = http.Get("https://target.example") }
