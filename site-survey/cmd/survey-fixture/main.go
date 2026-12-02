// survey-fixture is a loopback-only synthetic service, not a production server.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
)

func main() {
	port := flag.Int("port", 18080, "loopback port (0 selects an ephemeral port)")
	flag.Parse()
	if *port < 0 || *port > 65535 {
		log.Fatal("invalid port")
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "synthetic success") })
	mux.HandleFunc("/fail", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "synthetic failure", http.StatusServiceUnavailable)
	})
	fmt.Printf("Synthetic fixture listening on %s\n", l.Addr())
	log.Fatal(http.Serve(l, mux))
}
