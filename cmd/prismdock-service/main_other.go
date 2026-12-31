//go:build !windows

package main

import "fmt"

func main() {
	fmt.Println("prismdock-service is only supported on Windows")
}
