package p2_test

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/p2"
)

//go:embed testdata/directory-rights.component.wasm
var directoryRightsComponent []byte

func TestComponentDirectoryMutationRights(t *testing.T) {
	ctx := context.Background()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	const (
		mutateDirectory = 1 << 5
		readOnly        = 33
	)
	for _, tc := range []struct {
		name, export  string
		write, mutate bool
		flags, want   uint32
	}{
		{"mutable reopen", "probe", true, true, mutateDirectory, 0},
		{"rights dropped on reopen", "probe", true, true, 0, 200 + readOnly},
		{"read-only mount", "probe", false, false, 0, 200 + readOnly},
		{"rights escalation denied", "probe", false, false, mutateDirectory, 100 + readOnly},
		{"file creation through mutable reopen", "probe-file", true, true, mutateDirectory, 0},
		{"file creation needs directory mutation", "probe-file", true, true, 0, 300 + readOnly},
		{"file creation needs mount write", "probe-file", false, true, mutateDirectory, 300 + readOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cfg := p2.Config{Mounts: []p2.Preopen{{
				HostPath: root, GuestPath: "/", Read: true, Write: tc.write, MutateDirectory: tc.mutate,
			}}}
			err := p2.WithInstance(ctx, rt, directoryRightsComponent, cfg, func(in *component.Instance) error {
				status, err := component.OneResult[uint32](in.Invoke(ctx, tc.export, tc.flags))
				if err != nil {
					return err
				}
				if status != tc.want {
					return fmt.Errorf("probe status = %d, want %d", status, tc.want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filepath.Join(root, "created"))
			if tc.want == 0 {
				if err != nil {
					t.Fatal(err)
				}
				if wantDirectory := tc.export == "probe"; info.IsDir() != wantDirectory {
					t.Fatalf("created path is directory = %t, want %t", info.IsDir(), wantDirectory)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("created path should be absent, stat error = %v", err)
			}
		})
	}
}
