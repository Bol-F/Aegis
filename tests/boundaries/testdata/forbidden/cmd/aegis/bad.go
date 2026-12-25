// Command aegis uses a package that the check never reads.
package main

import (
	t "crypto/tls"

	_ "github.com/Bol-F/Aegis/pkg/client"
)

var _ = t.Dial
