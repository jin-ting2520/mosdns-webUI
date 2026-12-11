package rules

import (
	"errors"
	"fmt"
)

// GeoIPCategory describes one category in a v2ray geoip.dat file.
type GeoIPCategory struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// ParseGeoIPCategories lists categories in a v2ray geoip.dat file. The file is
// only stored/displayed for database management; current domain-based routing
// does not consume IP CIDRs.
func ParseGeoIPCategories(body []byte) ([]GeoIPCategory, error) {
	if len(body) == 0 || len(body) > maxSubscriptionSize {
		return nil, errors.New("geoip file must contain 1..20971520 bytes")
	}
	if detectDATKind(body) != datKindGeoIP {
		return nil, errors.New("file is not a v2ray geoip.dat")
	}
	out := make([]GeoIPCategory, 0, 64)
	pos := 0
	for pos < len(body) {
		field, wire, next, err := readPBKey(body, pos)
		if err != nil {
			return nil, fmt.Errorf("parse geoip .dat: %w", err)
		}
		pos = next
		switch wire {
		case 0:
			_, pos, err = readPBVarint(body, pos)
		case 1:
			pos += 8
		case 2:
			var payload []byte
			payload, pos, err = readPBBytes(body, pos)
			if err == nil && field == 1 {
				category, decodeErr := decodeGeoIPEntry(payload)
				if decodeErr != nil {
					return nil, decodeErr
				}
				if category.Count > 0 {
					out = append(out, category)
				}
			}
		case 5:
			pos += 4
		default:
			return nil, errors.New("unsupported geoip wire type")
		}
		if err != nil || pos > len(body) {
			return nil, errors.New("geoip .dat message is truncated")
		}
	}
	if len(out) == 0 {
		return nil, errors.New("geoip .dat contains no categories")
	}
	return out, nil
}

func decodeGeoIPEntry(data []byte) (GeoIPCategory, error) {
	category := GeoIPCategory{}
	pos := 0
	for pos < len(data) {
		field, wire, next, err := readPBKey(data, pos)
		if err != nil {
			return GeoIPCategory{}, fmt.Errorf("parse geoip entry: %w", err)
		}
		pos = next
		switch wire {
		case 0:
			_, pos, err = readPBVarint(data, pos)
		case 1:
			pos += 8
		case 2:
			var payload []byte
			payload, pos, err = readPBBytes(data, pos)
			if err != nil {
				return GeoIPCategory{}, fmt.Errorf("parse geoip entry: %w", err)
			}
			if field == 1 {
				category.Code = string(payload)
			} else if field == 2 {
				category.Count++
			}
		case 5:
			pos += 4
		default:
			return GeoIPCategory{}, errors.New("unsupported geoip entry wire type")
		}
		if err != nil || pos > len(data) {
			return GeoIPCategory{}, errors.New("geoip entry is truncated")
		}
	}
	return category, nil
}
