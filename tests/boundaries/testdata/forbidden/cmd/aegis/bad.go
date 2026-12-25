// Command aegis may use the system, but it starts no process and uses no package
// that the check never reads.
package main

import "C"

import (
	_ "os/exec"
	_ "plugin"
	_ "unsafe"

	_ "github.com/Bol-F/Aegis/pkg/client"
)
