package core

import (
	"regexp"
	"strconv"
)

// Only explicit billing marks count, not location numbers like "Hongkong 11".
var multiplier = regexp.MustCompile(`(?i)(?:[x×✕*]\s*([0-9]+(?:\.[0-9]+)?)|([0-9]+(?:\.[0-9]+)?)(?:\s*倍|[x×]))`)

func PremiumRate(name string) string {
	for _, match := range multiplier.FindAllStringSubmatch(name, -1) {
		f, _ := strconv.ParseFloat(match[1]+match[2], 64)
		if f > 1 {
			return match[1] + match[2]
		}
	}
	return ""
}
