package cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lolay/passbroker/internal/cli"
)

func TestRun_NotBuiltYet(t *testing.T) {
	t.Parallel()

	var out, errOut strings.Builder
	c := cli.New(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errOut})

	code := c.Run(t.Context(), []string{"status"})

	assert.Equal(t, 3, code)
	assert.Empty(t, out.String())
	assert.Equal(t, "passbroker dev: not built yet\n", errOut.String())
}
