// Command probe asks the kubernetes gate for the CRI endpoint, the way a
// binary selecting a Kubernetes component does. It prints "enabled" and exits
// 0 when the component is compiled in, and prints the gate's error to stderr
// and exits 3 when it is not.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"
)

func main() {
	err := kubernetes.Require(kubernetes.ComponentCRI)
	if err == nil {
		fmt.Println("enabled")
		return
	}
	fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, kubernetes.ErrNotBuilt) {
		os.Exit(3)
	}
	os.Exit(1)
}
