//go:build darwin && tinygo

package commandconfig

import (
	"os"
	"testing"
)

func TestTerminalUsesTinyGoDarwinLibcShim(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	if Terminal(reader) {
		t.Fatal("pipe reported as terminal")
	}
	Terminal(os.Stdin)
}
