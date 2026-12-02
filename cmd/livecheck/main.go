// Command livecheck exercises the real data adapters once. Yahoo and ECB need
// no key. EODHD is used only for a cross-check and spends a few of its daily
// calls; skip it with -eodhd=false.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/manupedreira/fehu/internal/data"
	"github.com/manupedreira/fehu/internal/data/ecb"
	"github.com/manupedreira/fehu/internal/data/eodhd"
	"github.com/manupedreira/fehu/internal/data/router"
	"github.com/manupedreira/fehu/internal/data/yahoo"
)

func main() {
	useEODHD := flag.Bool("eodhd", true, "cross-check against EODHD (spends calls)")
	flag.Parse()
	loadEnv(".env")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	y := yahoo.New()
	ids := []string{"SAN.MC", "SAP.XETRA", "ASML.AS", "ISAC.LSE", "AAPL.US", "ENEL.MI"}
	fmt.Println("== Yahoo ==")
	for _, id := range ids {
		q, err := y.Quote(ctx, id)
		if err != nil {
			fmt.Printf("FAIL quote %-10s %v\n", id, err)
			continue
		}
		fmt.Printf("OK   quote %-10s %s %s (age %s)\n", id, q.Price, q.Currency, time.Since(q.At).Round(time.Minute))
	}
	bars, err := y.History(ctx, "SAN.MC", time.Now().AddDate(-1, 0, 0), time.Now())
	fmt.Printf("%s history SAN.MC: %d bars, err=%v\n", status(err), len(bars), err)
	divs, err := y.Dividends(ctx, "SAN.MC", time.Now().AddDate(-2, 0, 0), time.Now())
	fmt.Printf("%s dividends SAN.MC: %d, err=%v\n", status(err), len(divs), err)

	fmt.Println("== ECB ==")
	e := ecb.New()
	for _, c := range []string{"USD", "GBP", "CHF"} {
		r, err := e.Rate(ctx, c, time.Now())
		fmt.Printf("%s EUR per 1 %s = %s err=%v\n", status(err), c, r, err)
	}

	if *useEODHD {
		fmt.Println("== Cross-check Yahoo vs EODHD ==")
		key := os.Getenv("MARKET_DATA_API_KEY")
		if key == "" {
			fmt.Println("SKIP no MARKET_DATA_API_KEY")
			return
		}
		eo := eodhd.New(key, 5)
		r := &router.Router{Routes: []router.Route{{Name: "yahoo", Provider: y}, {Name: "eodhd", Provider: eo}}}
		for _, id := range []string{"SAN.MC", "AAPL.US"} {
			a, errA := y.Quote(ctx, id)
			b, errB := eo.Quote(ctx, id)
			if errA != nil || errB != nil {
				fmt.Printf("FAIL %s yahoo=%v eodhd=%v\n", id, errA, errB)
				continue
			}
			diff := a.Price.Sub(b.Price).Abs().Div(b.Price).Mul(decimal.NewFromInt(100)).Round(2)
			fmt.Printf("OK   %s yahoo=%s eodhd=%s gap=%s%%\n", id, a.Price, b.Price, diff)
		}
		_ = r
		fmt.Printf("EODHD calls left today (this process): %d\n", eo.Remaining())
	}
	_ = data.ErrNotFound
}

func status(err error) string {
	if err != nil {
		return "FAIL"
	}
	return "OK  "
}

func loadEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") && os.Getenv(strings.TrimSpace(k)) == "" {
			os.Setenv(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
}
