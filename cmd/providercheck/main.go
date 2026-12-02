package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const base = "https://eodhd.com/api"

var (
	apiKey = ""
	client = &http.Client{Timeout: 25 * time.Second}
)

func main() {
	withNews := flag.Bool("news", false, "also test news (costs 5 calls)")
	flag.Parse()

	loadEnv(".env")
	apiKey = os.Getenv("MARKET_DATA_API_KEY")
	if apiKey == "" {
		fmt.Println("MARKET_DATA_API_KEY is empty: fill it in .env first")
		os.Exit(1)
	}

	account()
	exchanges()
	quotes()
	searchETF("IE00B6R52259")
	history("SAN.MC")
	dividends("SAN.MC")
	dividends("AAPL.US")
	earnings()
	if *withNews {
		news("AAPL.US")
	}
	account()
}

func loadEnv(path string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && os.Getenv(strings.TrimSpace(key)) == "" {
			os.Setenv(strings.TrimSpace(key), strings.TrimSpace(value))
		}
	}
}

func redact(text string) string {
	if apiKey == "" {
		return text
	}
	return strings.ReplaceAll(text, apiKey, "***")
}

func get(path string, params url.Values) (any, int, error) {
	if params == nil {
		params = url.Values{}
	}
	params.Set("api_token", apiKey)
	params.Set("fmt", "json")
	response, err := client.Get(base + path + "?" + params.Encode())
	if err != nil {
		return nil, 0, fmt.Errorf("%s", redact(err.Error()))
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)

	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return redact(strings.TrimSpace(string(body))), response.StatusCode, nil
	}
	return decoded, response.StatusCode, nil
}

func report(name string, status int, err error, detail string) bool {
	switch {
	case err != nil:
		fmt.Printf("FAIL  %-26s %v\n", name, err)
		return false
	case status != http.StatusOK:
		fmt.Printf("FAIL  %-26s HTTP %d: %s\n", name, status, truncate(detail, 160))
		return false
	default:
		fmt.Printf("OK    %-26s %s\n", name, detail)
		return true
	}
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

func account() {
	data, status, err := get("/user", nil)
	object, _ := data.(map[string]any)
	var parts []string
	for _, field := range []string{"subscriptionType", "apiRequests", "dailyRateLimit", "subscriptionMode"} {
		if value, ok := object[field]; ok {
			parts = append(parts, fmt.Sprintf("%s=%v", field, value))
		}
	}
	detail := strings.Join(parts, " ")
	if detail == "" {
		detail = fmt.Sprint(data)
	}
	report("account (plan and usage)", status, err, detail)
}

func exchanges() {
	data, status, err := get("/exchanges-list/", nil)
	list, _ := data.([]any)
	if err != nil || status != http.StatusOK || len(list) == 0 {
		report("exchange list", status, err, fmt.Sprint(data))
		return
	}
	found := map[string]bool{}
	for _, item := range list {
		if entry, ok := item.(map[string]any); ok {
			if code, ok := entry["Code"].(string); ok {
				found[code] = true
			}
		}
	}
	var missing []string
	for _, code := range []string{"MC", "XETRA", "PA", "AS", "LS", "MI", "LSE", "NYSE", "NASDAQ"} {
		if !found[code] {
			missing = append(missing, code)
		}
	}
	detail := fmt.Sprintf("%d exchanges listed", len(list))
	if len(missing) > 0 {
		detail += "; MISSING " + strings.Join(missing, ",")
	} else {
		detail += "; all v1 exchanges present"
	}
	report("exchange list", status, err, detail)
}

func quotes() {
	for _, symbol := range []string{"SAN.MC", "SAP.XETRA", "ASML.AS", "ISAC.LSE", "AAPL.US"} {
		data, status, err := get("/real-time/"+symbol, nil)
		object, _ := data.(map[string]any)
		detail := fmt.Sprint(data)
		if timestamp, ok := object["timestamp"].(float64); ok {
			age := time.Since(time.Unix(int64(timestamp), 0)).Round(time.Minute)
			detail = fmt.Sprintf("close=%v quote age=%s", object["close"], age)
		}
		report("quote "+symbol, status, err, detail)
	}
}

func searchETF(isin string) {
	data, status, err := get("/search/"+isin, nil)
	list, _ := data.([]any)
	var found []string
	for _, item := range list {
		if entry, ok := item.(map[string]any); ok {
			found = append(found, fmt.Sprintf("%v.%v(%v)", entry["Code"], entry["Exchange"], entry["Type"]))
		}
	}
	detail := fmt.Sprintf("%d listings for %s: %s", len(list), isin, truncate(strings.Join(found, " "), 140))
	if len(list) == 0 {
		detail = fmt.Sprint(data)
	}
	report("search ETF by ISIN", status, err, detail)
}

func history(symbol string) {
	from := time.Now().AddDate(-1, 0, 0).Format("2006-01-02")
	data, status, err := get("/eod/"+symbol, url.Values{"from": {from}, "period": {"d"}})
	list, _ := data.([]any)
	detail := fmt.Sprintf("%d daily bars since %s (volatility needs 60+)", len(list), from)
	if len(list) == 0 {
		detail = fmt.Sprint(data)
	}
	report("history "+symbol, status, err, detail)
}

func dividends(symbol string) {
	from := time.Now().AddDate(-2, 0, 0).Format("2006-01-02")
	data, status, err := get("/div/"+symbol, url.Values{"from": {from}})
	list, _ := data.([]any)
	detail := fmt.Sprint(data)
	if len(list) > 0 {
		last, _ := list[len(list)-1].(map[string]any)
		detail = fmt.Sprintf("%d payments; latest ex-date=%v payment=%v value=%v %v",
			len(list), last["date"], last["paymentDate"], last["value"], last["currency"])
	}
	report("dividends "+symbol, status, err, detail)
}

func earnings() {
	from := time.Now().Format("2006-01-02")
	to := time.Now().AddDate(0, 2, 0).Format("2006-01-02")
	data, status, err := get("/calendar/earnings", url.Values{
		"from": {from}, "to": {to}, "symbols": {"SAN.MC,AAPL.US"},
	})
	object, _ := data.(map[string]any)
	list, _ := object["earnings"].([]any)
	detail := fmt.Sprintf("%d upcoming reports for SAN.MC and AAPL.US", len(list))
	if object == nil {
		detail = fmt.Sprint(data)
	}
	report("earnings calendar", status, err, detail)
}

func news(symbol string) {
	data, status, err := get("/news", url.Values{"s": {symbol}, "limit": {"3"}})
	list, _ := data.([]any)
	detail := fmt.Sprintf("%d items", len(list))
	if len(list) == 0 {
		detail = fmt.Sprint(data)
	}
	report("news "+symbol, status, err, detail)
}
