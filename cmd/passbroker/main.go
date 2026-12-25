// Command passbroker lends your logins to an agent session, on your approval.
package main

import (
	"context"
	"os"

	"github.com/lolay/passbroker/internal/cli"
)

func main() {
	c := cli.New(cli.Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr})
	os.Exit(c.Run(context.Background(), os.Args[1:]))
}
