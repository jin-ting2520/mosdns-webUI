package rules

import (
	"errors"
	"fmt"
	"strings"
)

// v2ray geosite .dat support.
//
// geosite.dat is a protobuf GeoSiteList:
//
//	message GeoSiteList { repeated GeoSite entry = 1; }
//	message GeoSite { string country_code = 1; repeated Domain domain = 2; }
//	message Domain { Type type = 1; string value = 2; repeated Attribute attrs = 3; }
//	enum Type { Plain = 0; Regex = 1; Domain = 2; Full = 3; }
//
// The controller's subscription protocol carries suffix-matched domain sets, so
// Domain(2) entries map directly and Full(3) entries are approximated as suffix
// matches (a superset that is safe for block/route lists). Plain/Regex entries
// cannot be represented and are skipped.
type geositeEntry struct {
	code    string
	domains []geositeDomain
}

type geositeDomain struct {
	typ   uint64
	value string
}

type datKind int

const (
	datKindUnknown datKind = iota
	datKindGeoSite
	datKindGeoIP
)

// detectDATKind distinguishes geosite.dat (domain lists) from geoip.dat (CIDR
// lists). Both are protobuf files with a country_code + repeated nested entries;
// GeoSite.Domain starts with a varint type (wire 0), while GeoIP.CIDR starts with
// raw IP bytes (wire 2).
func detectDATKind(data []byte) datKind {
	pos := 0
	for pos < len(data) {
		field, wire, next, err := readPBKey(data, pos)
		if err != nil {
			return datKindUnknown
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
			if err == nil && field == 1 {
				if kind := detectDATEntryKind(payload); kind != datKindUnknown {
					return kind
				}
			}
		case 5:
			pos += 4
		default:
			return datKindUnknown
		}
		if err != nil || pos > len(data) {
			return datKindUnknown
		}
	}
	return datKindUnknown
}

func detectDATEntryKind(data []byte) datKind {
	pos := 0
	for pos < len(data) {
		field, wire, next, err := readPBKey(data, pos)
		if err != nil {
			return datKindUnknown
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
			if err == nil && field == 2 {
				if kind := detectDATDomainKind(payload); kind != datKindUnknown {
					return kind
				}
			}
		case 5:
			pos += 4
		default:
			return datKindUnknown
		}
		if err != nil || pos > len(data) {
			return datKindUnknown
		}
	}
	return datKindUnknown
}

func detectDATDomainKind(data []byte) datKind {
	pos := 0
	for pos < len(data) {
		field, wire, next, err := readPBKey(data, pos)
		if err != nil {
			return datKindUnknown
		}
		pos = next
		if field == 1 {
			switch wire {
			case 0:
				return datKindGeoSite
			case 2:
				return datKindGeoIP
			default:
				return datKindUnknown
			}
		}
		switch wire {
		case 0:
			_, pos, err = readPBVarint(data, pos)
		case 1:
			pos += 8
		case 2:
			_, pos, err = readPBBytes(data, pos)
		case 5:
			pos += 4
		default:
			return datKindUnknown
		}
		if err != nil || pos > len(data) {
			return datKindUnknown
		}
	}
	return datKindUnknown
}

func parseGeoSiteDAT(body []byte, codes []string) ([]string, error) {
	if len(body) == 0 || len(body) > maxSubscriptionSize {
		return nil, errors.New("subscription file must contain 1..20971520 bytes")
	}
	switch detectDATKind(body) {
	case datKindGeoIP:
		return nil, errors.New("检测到 geoip.dat（IP 段列表）。订阅源只支持 geosite.dat 域名列表；geoip.dat 用于 IP 分流/ipset，不能作为域名订阅。")
	case datKindUnknown:
		return nil, errors.New("无法识别的 .dat 文件，请确认上传的是 v2ray geosite.dat（域名列表），而不是 geoip.dat（IP 段）")
	}
	wanted := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		wanted[code] = struct{}{}
	}
	entries, err := decodeGeoSiteList(body)
	if err != nil {
		return nil, fmt.Errorf("parse geosite .dat: %w", err)
	}
	matchedCodes := 0
	skipped := 0
	seen := make(map[string]bool)
	patterns := make([]string, 0, 1024)
	for _, entry := range entries {
		if _, ok := wanted[entry.code]; !ok {
			continue
		}
		matchedCodes++
		for _, domain := range entry.domains {
			if domain.typ != 2 && domain.typ != 3 {
				skipped++
				continue
			}
			pattern, err := normalize(domain.value, "domain")
			if err != nil {
				skipped++
				continue
			}
			if !seen[pattern] {
				seen[pattern] = true
				patterns = append(patterns, pattern)
			}
		}
	}
	if matchedCodes == 0 {
		return nil, fmt.Errorf("geosite .dat does not contain requested category code(s) %s", strings.Join(codes, ","))
	}
	if len(patterns) == 0 {
		return nil, errors.New("geosite .dat contains no usable domain entries for the requested code(s)")
	}
	_ = skipped // skipped entries are only informational for now
	return patterns, nil
}

func decodeGeoSiteList(data []byte) ([]geositeEntry, error) {
	entries := make([]geositeEntry, 0, 64)
	pos := 0
	for pos < len(data) {
		field, wire, next, err := readPBKey(data, pos)
		if err != nil {
			return nil, err
		}
		pos = next
		switch wire {
		case 0:
			_, next, err = readPBVarint(data, pos)
			pos = next
		case 1:
			pos += 8
		case 2:
			var payload []byte
			payload, pos, err = readPBBytes(data, pos)
			if err == nil && field == 1 {
				entry, decodeErr := decodeGeoSite(payload)
				if decodeErr != nil {
					return nil, decodeErr
				}
				entries = append(entries, entry)
			}
		case 5:
			pos += 4
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type %d", wire)
		}
		if err != nil {
			return nil, err
		}
		if pos > len(data) {
			return nil, errors.New("geosite .dat message is truncated")
		}
	}
	return entries, nil
}

func decodeGeoSite(data []byte) (geositeEntry, error) {
	entry := geositeEntry{}
	pos := 0
	for pos < len(data) {
		field, wire, next, err := readPBKey(data, pos)
		if err != nil {
			return geositeEntry{}, err
		}
		pos = next
		switch wire {
		case 0:
			_, next, err = readPBVarint(data, pos)
			pos = next
		case 1:
			pos += 8
		case 2:
			var payload []byte
			payload, pos, err = readPBBytes(data, pos)
			if err != nil {
				return geositeEntry{}, err
			}
			switch field {
			case 1:
				entry.code = string(payload)
			case 2:
				domain, decodeErr := decodeGeoSiteDomain(payload)
				if decodeErr != nil {
					return geositeEntry{}, decodeErr
				}
				entry.domains = append(entry.domains, domain)
			}
		case 5:
			pos += 4
		default:
			return geositeEntry{}, fmt.Errorf("unsupported geosite wire type %d", wire)
		}
		if err != nil {
			return geositeEntry{}, err
		}
	}
	return entry, nil
}

func decodeGeoSiteDomain(data []byte) (geositeDomain, error) {
	domain := geositeDomain{}
	pos := 0
	for pos < len(data) {
		field, wire, next, err := readPBKey(data, pos)
		if err != nil {
			return geositeDomain{}, err
		}
		pos = next
		switch wire {
		case 0:
			var value uint64
			value, pos, err = readPBVarint(data, pos)
			if err == nil && field == 1 {
				domain.typ = value
			}
		case 1:
			pos += 8
		case 2:
			var payload []byte
			payload, pos, err = readPBBytes(data, pos)
			if err == nil && field == 2 {
				domain.value = string(payload)
			}
		case 5:
			pos += 4
		default:
			return geositeDomain{}, fmt.Errorf("unsupported domain wire type %d", wire)
		}
		if err != nil {
			return geositeDomain{}, err
		}
	}
	return domain, nil
}

func readPBKey(data []byte, pos int) (field int, wire int, next int, err error) {
	value, next, err := readPBVarint(data, pos)
	if err != nil {
		return 0, 0, pos, err
	}
	field = int(value >> 3)
	wire = int(value & 7)
	if field <= 0 {
		return 0, 0, pos, errors.New("invalid protobuf field number")
	}
	return field, wire, next, nil
}

func readPBVarint(data []byte, pos int) (uint64, int, error) {
	var value uint64
	for shift := uint(0); shift < 64; shift += 7 {
		if pos >= len(data) {
			return 0, pos, errors.New("protobuf varint is truncated")
		}
		b := data[pos]
		pos++
		value |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return value, pos, nil
		}
	}
	return 0, pos, errors.New("protobuf varint overflow")
}

func readPBBytes(data []byte, pos int) ([]byte, int, error) {
	length, next, err := readPBVarint(data, pos)
	if err != nil {
		return nil, pos, err
	}
	if length > uint64(len(data)-next) {
		return nil, pos, errors.New("protobuf length-delimited field exceeds message size")
	}
	end := next + int(length)
	return data[next:end], end, nil
}

// GeoSiteCategory describes one geosite category and its usable domain count.
type GeoSiteCategory struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// ParseGeoSiteCategories lists all categories in a geosite.dat file. Only
// categories with usable Domain/Full entries are returned.
func ParseGeoSiteCategories(body []byte) ([]GeoSiteCategory, error) {
	if len(body) == 0 || len(body) > maxSubscriptionSize {
		return nil, errors.New("subscription file must contain 1..20971520 bytes")
	}
	if detectDATKind(body) != datKindGeoSite {
		return nil, errors.New("file is not a v2ray geosite.dat")
	}
	entries, err := decodeGeoSiteList(body)
	if err != nil {
		return nil, fmt.Errorf("parse geosite .dat: %w", err)
	}
	out := make([]GeoSiteCategory, 0, len(entries))
	for _, entry := range entries {
		count := 0
		for _, domain := range entry.domains {
			if domain.typ != 2 && domain.typ != 3 {
				continue
			}
			if _, err := normalize(domain.value, "domain"); err == nil {
				count++
			}
		}
		if count > 0 {
			out = append(out, GeoSiteCategory{Code: entry.code, Count: count})
		}
	}
	return out, nil
}

// GeoSiteDomains extracts suffix domains for the requested category codes.
func GeoSiteDomains(body []byte, codes []string) ([]string, error) {
	return parseGeoSiteDAT(body, codes)
}
