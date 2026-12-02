package policy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"adaptivevpn/internal/splitroute"
)

const ripeEndpoint = "https://stat.ripe.net/data/country-resource-list/data.json"

type RUSnapshot struct {
	Date     string
	Prefixes []netip.Prefix
}

func FetchRU(ctx context.Context, client *http.Client, date string) (RUSnapshot, error) {
	values := url.Values{"resource": {"ru"}, "v4_format": {"prefix"}}
	if date != "" {
		if _, err := time.Parse(dateLayout, date); err != nil {
			return RUSnapshot{}, errors.New("expected an RU date in YYYY-MM-DD format")
		}
		values.Set("time", date)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, ripeEndpoint+"?"+values.Encode(), nil)
	if err != nil {
		return RUSnapshot{}, err
	}
	response, err := client.Do(request)
	if err != nil {
		return RUSnapshot{}, fmt.Errorf("query RIPEstat: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return RUSnapshot{}, fmt.Errorf("RIPEstat returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Status   string `json:"status"`
		Endpoint string `json:"data_call_name"`
		Data     struct {
			Country   string `json:"resource"`
			Time      string `json:"query_time"`
			Resources struct {
				IPv4 []netip.Prefix `json:"ipv4"`
			} `json:"resources"`
		} `json:"data"`
	}
	if err := decode(response.Body, &result, false); err != nil {
		return RUSnapshot{}, fmt.Errorf("decode RIPEstat: %w", err)
	}
	if result.Status != "ok" || result.Endpoint != "country-resource-list" ||
		(result.Data.Country != "" && !strings.EqualFold(result.Data.Country, "ru")) {
		return RUSnapshot{}, errors.New("RIPEstat did not return an RU country resource list")
	}
	snapshotTime, err := time.Parse(time.RFC3339, result.Data.Time)
	if err != nil {
		snapshotTime, err = time.Parse("2006-01-02T15:04:05", result.Data.Time)
	}
	if err != nil {
		return RUSnapshot{}, errors.New("RIPEstat did not return a valid snapshot time")
	}
	snapshotDate := snapshotTime.UTC().Format(dateLayout)
	if date != "" && snapshotDate != date {
		return RUSnapshot{}, errors.New("RIPEstat returned another snapshot date")
	}
	prefixes := result.Data.Resources.IPv4
	if len(prefixes) == 0 || len(prefixes) > maxPrefixes {
		return RUSnapshot{}, errors.New("RIPEstat returned an invalid number of IPv4 prefixes")
	}
	for i, prefix := range prefixes {
		if !publicPrefix(prefix) {
			return RUSnapshot{}, fmt.Errorf("RIPEstat prefix %d is not a canonical public IPv4 network", i+1)
		}
	}
	plan, err := splitroute.PlanIPv4(prefixes)
	if err != nil {
		return RUSnapshot{}, err
	}
	return RUSnapshot{Date: snapshotDate, Prefixes: plan.Direct}, nil
}
