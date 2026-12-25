//go:build !windows

package main

func readPEVersionProperties(string) map[string]string {
	return nil
}
