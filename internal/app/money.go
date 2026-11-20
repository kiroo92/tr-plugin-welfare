package app

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// money.go represents welfare balances, rewards, and consumption in integer
// units of 1e-8. HTTP amounts, saved accounts, and configuration use decimal
// strings with at most eight fractional digits, and checked addition protects
// the signed integer storage range. Amount formatting keeps these values
// suitable for the plugin's JSON records and wallet requests.
//
// Host consumption aggregates can contain database precision or floating-point
// summation tails beyond eight places. Consumption parsing validates the entire
// nonnegative decimal before discarding fractional subunits. Truncating the
// observed total keeps a value below a check-in or draw threshold below that
// threshold. Subsequent requests convert the host's cumulative total again.

const scale int64 = 100000000

type Amount int64

var decimalPattern = regexp.MustCompile("^-?(0|[1-9][0-9]{0,10})(\\.[0-9]{1,8})?$")

// consumptionPattern validates every host aggregate digit before fractional
// truncation can discard malformed suffixes or conceal a negative subunit.
var consumptionPattern = regexp.MustCompile("^(0|[1-9][0-9]{0,10})(\\.[0-9]+)?$")

func parseAmount(value string) (Amount, error) {
	if !decimalPattern.MatchString(value) {
		return 0, fmt.Errorf("invalid decimal amount")
	}
	negative := strings.HasPrefix(value, "-")
	parts := strings.Split(strings.TrimPrefix(value, "-"), ".")
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	digits := parts[0] + fraction + strings.Repeat("0", 8-len(fraction))
	if negative {
		digits = "-" + digits
	}
	units, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount exceeds storage range: %w", err)
	}
	return Amount(units), nil
}

// parseConsumption converts a nonnegative host aggregate to whole monetary
// units. It accepts plain decimal text, validates all digits, and rejects values
// whose truncated units exceed the signed integer storage range. Host totals
// may include more than eight fractional places, so conversion discards their
// subunit remainder using text operations. A total below a reward threshold
// therefore stays below it, and later observations recalculate from the host's
// cumulative amount.
func parseConsumption(value string) (Amount, error) {
	if !consumptionPattern.MatchString(value) {
		return 0, fmt.Errorf("invalid consumption decimal")
	}
	point := strings.IndexByte(value, '.')
	if point >= 0 && len(value)-point-1 > 8 {
		// The host aggregate can exceed account precision. Discard subunits so
		// normalization cannot advance consumption across a configured reward threshold.
		value = value[:point+1+8]
	}
	return parseAmount(value)
}

func (amount Amount) String() string {
	prefix := ""
	var magnitude uint64
	if amount < 0 {
		prefix = "-"
		magnitude = uint64(-(int64(amount) + 1)) + 1
	} else {
		magnitude = uint64(amount)
	}
	fraction := strings.TrimRight(fmt.Sprintf("%08d", magnitude%uint64(scale)), "0")
	for len(fraction) < 2 {
		fraction += "0"
	}
	return fmt.Sprintf("%s%d.%s", prefix, magnitude/uint64(scale), fraction)
}

func (amount Amount) MarshalJSON() ([]byte, error) { return json.Marshal(amount.String()) }

func (amount *Amount) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return fmt.Errorf("amount must be a decimal string: %w", err)
	}
	parsed, err := parseAmount(text)
	if err != nil {
		return err
	}
	*amount = parsed
	return nil
}

func addAmount(current, delta Amount) (Amount, error) {
	if delta > 0 && current > Amount(math.MaxInt64)-delta {
		return 0, fmt.Errorf("amount overflow")
	}
	if delta < 0 && (delta == Amount(math.MinInt64) || current < -delta) {
		return 0, fmt.Errorf("insufficient welfare balance")
	}
	return current + delta, nil
}
