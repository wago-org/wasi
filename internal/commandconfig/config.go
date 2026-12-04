package commandconfig

import (
	"io"
	"os"
)

// Config is the JSON shape shared by component command providers.
type Config[Mount, Limits any] struct {
	Stdin  *string   `json:"stdin,omitempty"`
	Stdout *string   `json:"stdout,omitempty"`
	Stderr *string   `json:"stderr,omitempty"`
	Env    *[]string `json:"env,omitempty"`
	Mounts *[]Mount  `json:"mounts,omitempty"`
	Limits *Limits   `json:"limits,omitempty"`
}

func (c Config[Mount, Limits]) IO() (stdin io.Reader, stdout, stderr io.Writer) {
	stdin, stdout, stderr = os.Stdin, os.Stdout, os.Stderr
	if c.Stdin != nil && *c.Stdin == "eof" {
		stdin = nil
	}
	if c.Stdout != nil && *c.Stdout == "discard" {
		stdout = io.Discard
	}
	if c.Stderr != nil && *c.Stderr == "discard" {
		stderr = io.Discard
	}
	return
}
