// Package enforce leaves the process in every way that needs no http.Get.
package enforce

import "C"

import (
	"crypto/tls"
	"log/syslog"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httputil"
	"net/rpc"
	"net/smtp"
	"net/textproto"
	"os"
	"os/exec"
	"plugin"
	"syscall"
	"unsafe"

	"golang.org/x/oauth2"

	root "github.com/Bol-F/Aegis"
	"github.com/Bol-F/Aegis/pkg/client"
)

var (
	_, _ = tls.Dial("tcp", "target.example:443", nil)
	_    = syslog.Dial
	_    = net.ListenPacket
	_    = http.DefaultTransport
	_    = cgi.Handler{}
	_    = httputil.NewSingleHostReverseProxy
	_    = rpc.Dial
	_    = smtp.Dial
	_    = textproto.Dial
	_    = os.StartProcess
	_    = exec.Command
	_    = plugin.Open
	_    = syscall.Exec
	_    = unsafe.Pointer(nil)
	_    = oauth2.NewClient
	_    = root.Fetch
	_    = client.New
)
