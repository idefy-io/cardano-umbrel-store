package main

import (
	"net"
)

// Compact 100% offline IPv4 prefix → region/city/coordinates table.
// Copied from relay-dashboard so Amaru Globe / P2P Orbit share the same lookup.

type geoEntry struct {
	prefix uint32
	mask   uint32
	bits   uint8
	code   string
	region string
	lat    float64
	lon    float64
}

type geoResult struct {
	Code   string
	Region string
	Lat    *float64
	Lon    *float64
	Mapped bool
}

// Compact 100% offline IPv4 prefix -> region/city/coordinates table covering
// major cloud, bare-metal hosting, and RIR blocks commonly used by Cardano
// relays. Zero external network lookups. Longest-prefix match wins.
var geoTable []geoEntry

func mustCIDR(cidr, code, region string, lat, lon float64) geoEntry {
	ip, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		panic("invalid embedded CIDR " + cidr + ": " + err.Error())
	}
	v4 := ip.To4()
	if v4 == nil {
		panic("non-IPv4 CIDR " + cidr)
	}
	ones, _ := ipnet.Mask.Size()
	p := uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3])
	var m uint32
	if ones > 0 {
		m = ^uint32(0) << (32 - uint(ones))
	}
	return geoEntry{prefix: p & m, mask: m, bits: uint8(ones), code: code, region: region, lat: lat, lon: lon}
}

func init() {
	raw := []struct {
		cidr, code, region string
		lat, lon           float64
	}{
		// Hetzner Online (Germany: Falkenstein/Nuremberg/Frankfurt, Finland: Helsinki, US: Ashburn/Hillsboro)
		{"5.9.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"49.12.0.0/15", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"78.46.0.0/15", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"88.198.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"116.202.0.0/15", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"136.243.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"138.201.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"144.76.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"148.251.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"159.69.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"168.119.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"176.9.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"195.201.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"65.21.0.0/16", "HEL", "Helsinki, FI", 60.17, 24.94},
		{"65.108.0.0/15", "HEL", "Helsinki, FI", 60.17, 24.94},
		{"95.216.0.0/15", "HEL", "Helsinki, FI", 60.17, 24.94},
		{"135.181.0.0/16", "HEL", "Helsinki, FI", 60.17, 24.94},
		{"5.161.0.0/16", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"5.78.0.0/16", "PDX", "Hillsboro, US-West", 45.52, -122.99},

		// AWS major regions (Cardano relays & IOG/Intersect bootstraps)
		{"3.80.0.0/12", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"3.208.0.0/12", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"18.204.0.0/14", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"34.192.0.0/12", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"44.192.0.0/11", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"52.0.0.0/11", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"54.80.0.0/12", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"54.144.0.0/12", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"54.160.0.0/12", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"54.224.0.0/12", "IAD", "Ashburn, US-East", 38.95, -77.46},
		{"3.120.0.0/13", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"18.184.0.0/14", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"18.192.0.0/13", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"35.156.0.0/14", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"52.57.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"54.93.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"3.8.0.0/14", "LHR", "London, UK", 51.51, -0.13},
		{"18.130.0.0/15", "LHR", "London, UK", 51.51, -0.13},
		{"35.176.0.0/14", "LHR", "London, UK", 51.51, -0.13},
		{"52.56.0.0/16", "LHR", "London, UK", 51.51, -0.13},
		{"13.36.0.0/14", "CDG", "Paris, FR", 48.86, 2.35},
		{"15.188.0.0/14", "CDG", "Paris, FR", 48.86, 2.35},
		{"35.180.0.0/15", "CDG", "Paris, FR", 48.86, 2.35},
		{"34.240.0.0/13", "DUB", "Dublin, IE", 53.35, -6.26},
		{"52.16.0.0/14", "DUB", "Dublin, IE", 53.35, -6.26},
		{"54.154.0.0/15", "DUB", "Dublin, IE", 53.35, -6.26},
		{"13.52.0.0/14", "SJC", "San Jose, US-West", 37.34, -121.89},
		{"54.153.0.0/16", "SJC", "San Jose, US-West", 37.34, -121.89},
		{"34.208.0.0/12", "SEA", "Seattle, US-West", 47.61, -122.33},
		{"52.32.0.0/13", "SEA", "Seattle, US-West", 47.61, -122.33},
		{"54.184.0.0/13", "SEA", "Seattle, US-West", 47.61, -122.33},
		{"3.96.0.0/14", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"15.222.0.0/15", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"35.182.0.0/15", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"13.112.0.0/14", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"18.176.0.0/13", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"52.192.0.0/13", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"54.238.0.0/15", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"13.212.0.0/14", "SIN", "Singapore, SG", 1.35, 103.82},
		{"18.136.0.0/13", "SIN", "Singapore, SG", 1.35, 103.82},
		{"52.74.0.0/15", "SIN", "Singapore, SG", 1.35, 103.82},
		{"13.236.0.0/14", "SYD", "Sydney, AU", -33.87, 151.21},
		{"52.62.0.0/15", "SYD", "Sydney, AU", -33.87, 151.21},
		{"18.228.0.0/14", "GRU", "São Paulo, BR", -23.55, -46.63},
		{"54.94.0.0/16", "GRU", "São Paulo, BR", -23.55, -46.63},
		{"54.232.0.0/15", "GRU", "São Paulo, BR", -23.55, -46.63},

		// OVHcloud (France, Canada, Germany, UK, Singapore)
		{"51.38.0.0/16", "CDG", "Paris, FR", 48.86, 2.35},
		{"51.68.0.0/16", "CDG", "Paris, FR", 48.86, 2.35},
		{"51.75.0.0/16", "CDG", "Paris, FR", 48.86, 2.35},
		{"51.77.0.0/16", "CDG", "Paris, FR", 48.86, 2.35},
		{"51.83.0.0/16", "CDG", "Paris, FR", 48.86, 2.35},
		{"51.91.0.0/16", "CDG", "Paris, FR", 48.86, 2.35},
		{"54.36.0.0/15", "CDG", "Paris, FR", 48.86, 2.35},
		{"141.94.0.0/15", "CDG", "Paris, FR", 48.86, 2.35},
		{"51.79.0.0/16", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"51.161.0.0/16", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"51.222.0.0/16", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"142.44.128.0/17", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"198.27.64.0/18", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"51.89.0.0/16", "LHR", "London, UK", 51.51, -0.13},

		// DigitalOcean (NYC, SFO, AMS, FRA, LON, SGP, TOR)
		{"104.131.0.0/16", "IAD", "New York, US-East", 40.71, -74.01},
		{"134.122.0.0/16", "IAD", "New York, US-East", 40.71, -74.01},
		{"137.184.0.0/16", "IAD", "New York, US-East", 40.71, -74.01},
		{"143.198.0.0/16", "SJC", "San Francisco, US-West", 37.77, -122.42},
		{"157.245.0.0/16", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"159.89.0.0/16", "YYZ", "Toronto, CA", 43.65, -79.38},
		{"161.35.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"164.90.0.0/15", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"165.22.0.0/16", "LHR", "London, UK", 51.51, -0.13},
		{"167.71.0.0/16", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"178.128.0.0/16", "SIN", "Singapore, SG", 1.35, 103.82},
		{"188.166.0.0/16", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"206.189.0.0/16", "LHR", "London, UK", 51.51, -0.13},

		// Contabo (Germany, US, Singapore)
		{"5.189.128.0/18", "FRA", "Nuremberg, DE", 49.45, 11.08},
		{"38.242.128.0/17", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"85.239.224.0/19", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"109.199.96.0/19", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"161.97.64.0/18", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"173.212.192.0/18", "FRA", "Nuremberg, DE", 49.45, 11.08},
		{"173.249.0.0/18", "FRA", "Nuremberg, DE", 49.45, 11.08},
		{"207.180.192.0/18", "ORD", "St. Louis, US-Central", 38.63, -90.20},
		{"144.91.64.0/18", "SEA", "Seattle, US-West", 47.61, -122.33},

		// Vultr / Choopa
		{"45.32.0.0/16", "IAD", "New Jersey, US-East", 40.73, -74.17},
		{"45.63.0.0/16", "ORD", "Chicago, US-Central", 41.88, -87.63},
		{"45.76.0.0/16", "LAX", "Los Angeles, US-West", 34.05, -118.24},
		{"45.77.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"66.42.32.0/19", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"108.61.0.0/16", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"149.28.0.0/16", "MIA", "Miami, US-East", 25.76, -80.19},
		{"207.148.0.0/16", "DFW", "Dallas, US-Central", 32.78, -96.80},

		// Linode / Akamai
		{"45.33.0.0/16", "DFW", "Dallas, US-Central", 32.78, -96.80},
		{"45.56.64.0/18", "IAD", "Newark, US-East", 40.74, -74.17},
		{"45.79.0.0/16", "SJC", "Fremont, US-West", 37.55, -121.99},
		{"139.162.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"172.104.0.0/15", "LHR", "London, UK", 51.51, -0.13},
		{"172.232.0.0/14", "AMS", "Amsterdam, NL", 52.37, 4.90},

		// Google Cloud
		{"34.64.0.0/10", "ORD", "Council Bluffs, US-Central", 41.26, -95.86},
		{"35.184.0.0/13", "ORD", "US-Central", 41.88, -87.63},
		{"35.192.0.0/12", "IAD", "US-East", 38.95, -77.46},
		{"35.224.0.0/12", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"35.240.0.0/13", "SIN", "Singapore, SG", 1.35, 103.82},

		// Microsoft Azure
		{"13.64.0.0/11", "IAD", "Virginia, US-East", 38.95, -77.46},
		{"20.0.0.0/11", "IAD", "Virginia, US-East", 38.95, -77.46},
		{"40.64.0.0/10", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"51.104.0.0/14", "LHR", "London, UK", 51.51, -0.13},

		// Netcup / Scaleway / Leaseweb / Oracle
		{"46.38.224.0/19", "FRA", "Nuremberg, DE", 49.45, 11.08},
		{"94.16.104.0/21", "FRA", "Nuremberg, DE", 49.45, 11.08},
		{"152.53.0.0/16", "FRA", "Vienna / DE", 48.21, 16.37},
		{"51.15.0.0/16", "CDG", "Paris, FR", 48.86, 2.35},
		{"51.158.0.0/15", "CDG", "Paris, FR", 48.86, 2.35},
		{"85.17.0.0/16", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"95.211.0.0/16", "AMS", "Amsterdam, NL", 52.37, 4.90},
		{"129.146.0.0/16", "PHX", "Phoenix, US-West", 33.45, -112.07},
		{"132.145.0.0/16", "FRA", "Frankfurt, DE", 50.11, 8.68},
		{"140.238.0.0/16", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"150.136.0.0/16", "IAD", "Ashburn, US-East", 38.95, -77.46},

		// Regional / RIR fallback blocks (broad /8s & /7s for unmapped public relays)
		{"2.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"5.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"31.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"37.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"46.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"62.0.0.0/8", "EU", "Europe (RIPE)", 52.37, 4.90},
		{"77.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"78.0.0.0/7", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"80.0.0.0/6", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"84.0.0.0/6", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"88.0.0.0/6", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"92.0.0.0/6", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"176.0.0.0/7", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"178.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"185.0.0.0/8", "EU", "Europe (RIPE)", 52.37, 4.90},
		{"188.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"193.0.0.0/8", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"194.0.0.0/7", "EU", "Europe (RIPE)", 50.11, 8.68},
		{"212.0.0.0/7", "EU", "Europe (RIPE)", 51.51, -0.13},

		{"23.0.0.0/8", "NA", "North America (ARIN)", 38.95, -77.46},
		{"24.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"45.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"50.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"63.0.0.0/8", "NA", "North America (ARIN)", 38.95, -77.46},
		{"64.0.0.0/6", "NA", "North America (ARIN)", 39.83, -98.58},
		{"68.0.0.0/6", "NA", "North America (ARIN)", 39.83, -98.58},
		{"72.0.0.0/6", "NA", "North America (ARIN)", 39.83, -98.58},
		{"96.0.0.0/6", "NA", "North America (ARIN)", 39.83, -98.58},
		{"104.0.0.0/8", "NA", "North America (ARIN)", 37.34, -121.89},
		{"107.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"108.0.0.0/8", "NA", "North America (ARIN)", 38.95, -77.46},
		{"142.0.0.0/8", "YYZ", "Canada (ARIN)", 43.65, -79.38},
		{"144.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"162.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"173.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"174.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"184.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"198.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"199.0.0.0/8", "NA", "North America (ARIN)", 39.83, -98.58},
		{"204.0.0.0/6", "NA", "North America (ARIN)", 39.83, -98.58},
		{"208.0.0.0/7", "NA", "North America (ARIN)", 39.83, -98.58},

		{"1.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"14.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"27.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"36.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"42.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 1.35, 103.82},
		{"43.0.0.0/8", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"49.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 1.35, 103.82},
		{"58.0.0.0/7", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"60.0.0.0/7", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"101.0.0.0/8", "SYD", "Sydney, AU", -33.87, 151.21},
		{"103.0.0.0/8", "SIN", "Singapore, SG", 1.35, 103.82},
		{"106.0.0.0/8", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"110.0.0.0/7", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"112.0.0.0/6", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"116.0.0.0/6", "AP", "Asia-Pacific (APNIC)", 1.35, 103.82},
		{"120.0.0.0/6", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"124.0.0.0/7", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"126.0.0.0/8", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"133.0.0.0/8", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"150.0.0.0/8", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"153.0.0.0/8", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"175.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 1.35, 103.82},
		{"180.0.0.0/8", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},
		{"182.0.0.0/7", "AP", "Asia-Pacific (APNIC)", 1.35, 103.82},
		{"202.0.0.0/7", "AP", "Asia-Pacific (APNIC)", 1.35, 103.82},
		{"210.0.0.0/7", "NRT", "Tokyo, JP", 35.68, 139.69},
		{"218.0.0.0/7", "AP", "Asia-Pacific (APNIC)", 35.68, 139.69},

		{"177.0.0.0/8", "GRU", "São Paulo, BR", -23.55, -46.63},
		{"179.0.0.0/8", "SA", "Latin America (LACNIC)", -23.55, -46.63},
		{"181.0.0.0/8", "BOG", "Bogotá, CO", 4.71, -74.07},
		{"186.0.0.0/7", "MEX", "Mexico City, MX", 19.43, -99.13},
		{"189.0.0.0/8", "MEX", "Mexico City, MX", 19.43, -99.13},
		{"190.0.0.0/8", "BOG", "Bogotá, CO", 4.71, -74.07},
		{"191.0.0.0/8", "GRU", "São Paulo, BR", -23.55, -46.63},
		{"200.0.0.0/7", "GRU", "São Paulo, BR", -23.55, -46.63},

		{"41.0.0.0/8", "AF", "Africa (AFRINIC)", -26.20, 28.05},
		{"102.0.0.0/8", "AF", "Africa (AFRINIC)", -26.20, 28.05},
		{"105.0.0.0/8", "AF", "Africa (AFRINIC)", -26.20, 28.05},
		{"154.0.0.0/8", "AF", "Africa (AFRINIC)", -26.20, 28.05},
		{"196.0.0.0/7", "AF", "Africa (AFRINIC)", -26.20, 28.05},
	}
	geoTable = make([]geoEntry, 0, len(raw))
	for _, r := range raw {
		geoTable = append(geoTable, mustCIDR(r.cidr, r.code, r.region, r.lat, r.lon))
	}
}

func lookupGeoIP(ipStr string) geoResult {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return geoResult{Code: "EXT", Region: "Unmapped", Mapped: false}
	}
	v4 := ip.To4()
	if v4 == nil {
		return geoResult{Code: "IP6", Region: "IPv6 · Unmapped", Mapped: false}
	}
	// Private / loopback / link-local ranges stay unmapped
	if v4[0] == 10 || v4[0] == 127 || (v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31) || (v4[0] == 192 && v4[1] == 168) || (v4[0] == 169 && v4[1] == 254) {
		return geoResult{Code: "LAN", Region: "Local network", Mapped: false}
	}
	n := uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3])
	var best *geoEntry
	for i := range geoTable {
		e := &geoTable[i]
		if (n & e.mask) == e.prefix {
			if best == nil || e.bits > best.bits {
				best = e
			}
		}
	}
	if best == nil {
		return geoResult{Code: "EXT", Region: "Unmapped", Mapped: false}
	}
	lat, lon := best.lat, best.lon
	return geoResult{
		Code:   best.code,
		Region: best.region,
		Lat:    &lat,
		Lon:    &lon,
		Mapped: true,
	}
}
