// Package client hides below a folder that the go command skips in patterns.
package client

import "net/http"

var _, _ = http.Get("https://target.example")
