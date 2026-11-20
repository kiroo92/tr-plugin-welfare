package app

import "testing"

// TestParseConsumptionTruncatesHostPrecision covers database precision and
// aggregate floating-point tails. Conversion must retain whole 1e-8 units and
// keep values below a reward threshold below that threshold.
func TestParseConsumptionTruncatesHostPrecision(t *testing.T) {
	tests := []struct {
		name  string // consumption representation under test
		input string // host decimal aggregate text
		want  Amount // complete monetary storage units
	}{
		{name: "zero", input: "0", want: 0},
		{name: "integer", input: "10", want: 10 * Amount(scale)},
		{name: "eight places", input: "0.68929933", want: 68929933},
		{name: "production failure", input: "0.737426255", want: 73742625},
		{name: "database precision", input: "12.3233835860", want: 1232338358},
		{name: "float tail", input: "0.10000000000000002", want: 10000000},
		{name: "subunit", input: "0.000000009", want: 0},
		{name: "below checkin threshold", input: "0.999999999", want: 99999999},
		{name: "below draw threshold", input: "9.999999999999998", want: 999999999},
		{name: "above draw threshold", input: "10.000000000000002", want: 1000000000},
		{name: "storage maximum", input: "92233720368.547758070", want: Amount(9223372036854775807)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseConsumption(test.input)
			if err != nil || got != test.want {
				t.Fatalf("parseConsumption(%q) = %s, %v; want %s", test.input, got, err, test.want)
			}
		})
	}
}

// TestParseConsumptionRejectsInvalidTotals covers invalid host decimal values,
// including negative subunits and malformed discarded digits. Truncation must
// not turn an invalid or overflowing total into an accepted consumption amount.
func TestParseConsumptionRejectsInvalidTotals(t *testing.T) {
	for _, input := range []string{
		"", "-1", "-0.000000001", "-0", "+1", "01", ".1", "1.",
		"1e2", "NaN", "Inf", " 1", "1 ", "0.123456789x",
		"0.123456789.1", "92233720368.54775808", "999999999999.1",
	} {
		t.Run(input, func(t *testing.T) {
			if _, err := parseConsumption(input); err == nil {
				t.Fatalf("accepted invalid consumption %q", input)
			}
		})
	}
}
