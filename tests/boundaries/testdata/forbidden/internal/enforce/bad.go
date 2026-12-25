// Package enforce opens connections in every way that needs no http.Get.
package enforce

import "C"

import (
	"crypto/tls"
	"net/http"
	"net/http/httputil"
	"net/rpc"
	"net/smtp"
	"os/exec"
	"plugin"
	"unsafe"

	"github.com/Bol-F/Aegis/pkg/client"
)

var (
	_, _ = tls.Dial("tcp", "target.example:443", nil)
	_    = http.DefaultTransport
	_    = httputil.NewSingleHostReverseProxy
	_    = rpc.Dial
	_    = smtp.Dial
	_    = exec.Command
	_    = plugin.Open
	_    = unsafe.Pointer(nil)
	_    = client.New
)
