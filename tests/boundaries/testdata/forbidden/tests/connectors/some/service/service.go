// Package service is the synthetic service of a test connector.
package service

import "net/http"

var _ = http.ListenAndServeTLS
