package main

import (
	"math"
	"strconv"
	"strings"
)

const maxPriceHelp = "The most you accept to pay per month; a higher live price is refused (409 price_changed) before anything is created or charged"

// applyMaxPrice puts --max-price into the request body as max_price_monthly (a number of 0 or more).
func applyMaxPrice(c *Ctx, body map[string]any) error {
	raw := strings.TrimSpace(c.String("max-price"))
	if raw == "" {
		return nil
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return usagef("--max-price must be a number of 0 or more, for example 4.49")
	}
	body["max_price_monthly"] = n
	return nil
}
