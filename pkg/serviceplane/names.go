package serviceplane

// IsDNSLabel reports whether s is a lower-case DNS label, 1 to 63 of a-z,
// 0-9 and - that neither begin nor end with -: what a service, a namespace
// and an A/B slot must each be named by.
func IsDNSLabel(s string) bool { return dnsLabel.MatchString(s) }
