// Command entrypoint chooses which BLACKBOX process this container runs.
//
// Platforms build one image and run it without a command override, so the image needs a
// single default process per container. SERVICE selects it: api (default), worker or probe.
// Compose and Brimble set SERVICE instead of rewriting the command.
package main

import (
	"fmt"
	"os"
	"syscall"
)

func main() {
	service := os.Getenv("SERVICE")
	if service == "" {
		service = "api"
	}
	var bin string
	switch service {
	case "api", "worker", "probe":
		bin = "/app/" + service
	default:
		fmt.Fprintf(os.Stderr, "entrypoint: unknown SERVICE %q (want api, worker or probe)\n", service)
		os.Exit(2)
	}
	if err := syscall.Exec(bin, []string{bin}, os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "entrypoint: start %s: %v\n", bin, err)
		os.Exit(1)
	}
}
