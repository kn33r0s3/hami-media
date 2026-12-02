package main

import (
	"fmt"
	"os"

	"github.com/kn33r0s3/hami-media/internal/hamicore"
)

func main() {
	if err := hamicore.Run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "hami-core: %v\n", err)
		os.Exit(1)
	}
}
