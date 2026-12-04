package p2_test

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/p2"
)

//go:embed testdata/poll-list.component.wasm
var pollListComponent []byte

func TestComponentPollsListOfBorrowedPollables(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	err = p2.WithInstance(ctx, rt, pollListComponent, p2.Config{}, func(in *component.Instance) error {
		status, err := component.OneResult[uint32](in.Invoke(ctx, "poll"))
		if err != nil {
			return err
		}
		if status != 0 {
			return fmt.Errorf("poll returned incorrect ready indexes")
		}
		_, err = in.Invoke(ctx, "wrong-resource")
		if err == nil || !strings.Contains(err.Error(), "not pollable") {
			return fmt.Errorf("expected resource type error, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
