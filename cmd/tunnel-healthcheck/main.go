// Command tunnel-healthcheck probes only the container-local tunnel runtime.
package main

import (
	"net/http"
	"os"
	"time"
)

func main() {
	path := "/healthz"
	if len(os.Args) == 2 && os.Args[1] == "-ready" {
		path = "/readyz"
	} else if len(os.Args) != 1 {
		os.Exit(1)
	}
	if !healthy("http://127.0.0.1:8080" + path) {
		os.Exit(1)
	}
}

func healthy(url string) bool {
	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
