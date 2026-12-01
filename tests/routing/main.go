// The routing probe turns a RIPEstat snapshot into a platform-neutral IPv4 plan.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"

	"adaptivevpn/internal/splitroute"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatalf("usage: %s <ripestat-snapshot.json>", os.Args[0])
	}
	if err := run(os.Args[1], os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func run(path string, output io.Writer) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var snapshot struct {
		Status string `json:"status"`
		Data   struct {
			QueryTime string `json:"query_time"`
			Resources struct {
				IPv4 []netip.Prefix `json:"ipv4"`
			} `json:"resources"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return fmt.Errorf("decode RIPEstat response: %w", err)
	}
	ipv4 := snapshot.Data.Resources.IPv4
	if snapshot.Status != "ok" || snapshot.Data.QueryTime == "" || len(ipv4) == 0 {
		return fmt.Errorf("RIPEstat response has no successful IPv4 snapshot")
	}
	plan, err := splitroute.PlanIPv4(ipv4)
	if err != nil {
		return err
	}
	result := struct {
		QueryTime  string `json:"query_time"`
		InputCount int    `json:"input_count"`
		splitroute.IPv4Plan
	}{
		QueryTime:  snapshot.Data.QueryTime,
		InputCount: len(ipv4),
		IPv4Plan:   plan,
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}
