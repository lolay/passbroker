// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

func TestExitCode(t *testing.T) {
	t.Parallel()

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	failure := errors.New("boom")

	tests := []struct {
		ctx     context.Context
		err     error
		name    string
		want    int
		started bool
	}{
		{t.Context(), nil, "success", 0, true},
		{cancelled, nil, "success despite an interrupt", 0, true},
		{t.Context(), failure, "a failure", 1, true},
		{t.Context(), fmt.Errorf("ask: %w", &exitError{code: 5, err: failure}), "an error naming its code", 5, true},
		{t.Context(), failure, "a bad command line", 3, false},
		{cancelled, context.Canceled, "interrupted", 130, true},
		{cancelled, &exitError{code: 1, err: failure}, "interrupted, whatever the error says", 130, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, exitCode(tt.ctx, tt.err, tt.started))
		})
	}
}

func TestPrintError_Interrupted_PrintsNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	printError(&out, &cobra.Command{Use: "passbroker"}, nil, true, fmt.Errorf("wait for approval: %w", context.Canceled))

	assert.Empty(t, out.String())
}
