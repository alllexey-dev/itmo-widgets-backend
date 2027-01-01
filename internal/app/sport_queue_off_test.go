//go:build !sportqueue

package app

import "strings"

// notBuilt tells the operations of docs/openapi.json that only a build with the closed sport queues answers.
func notBuilt(path string) bool {
	for _, prefix := range []string{"/api/sport/auto-sign/", "/api/sport/free-sign/", "/api/sport/sections/",
		"/api/sport/attempts/", "/api/client/sport/attempts/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}
