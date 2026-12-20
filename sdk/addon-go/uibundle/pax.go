package uibundle

import (
	"strconv"
	"strings"
)

const (
	// paxSize is the PAX record of an entry's size, which every reader reads alike only in
	// decimalDigits.
	paxSize       = "size"
	decimalDigits = "0123456789"
	// paxRecordFrame is what a PAX record holds besides its key, value and length: the space
	// after the length, "=" and the closing newline.
	paxRecordFrame = len(" =\n")
)

// paxRecordsFault is why tar readers read one of records otherwise, "" when they read them
// alike: the reason of the least key at fault, so the same bytes get the same refusal.
func paxRecordsFault(records map[string]string) string {
	least, reason := "", ""
	for key, value := range records {
		if r := paxRecordFault(key, value); r != "" && (reason == "" || key < least) {
			least, reason = key, r
		}
	}
	return reason
}

// paxRecordFault is why tar readers read the PAX record key=value otherwise, "" when they
// read it alike.
func paxRecordFault(key, value string) string {
	switch {
	case value == "":
		return "its PAX record " + key + " has no value: archive/tar keeps the header's field then, Python's tarfile and bsdtar take none"
	case key == paxSize && strings.Trim(value, decimalDigits) != "":
		return "its PAX record size holds more than decimal digits: archive/tar reads +44 as 44, bsdtar as 0"
	}
	return ""
}

// paxRecordsSize is the size of records as POSIX writes them: each "%d %s=%s\n" once, its
// length counting itself in decimal digits. archive/tar also reads a length with a sign or
// zeros before it and a key twice, the last one counting, so their records are larger.
func paxRecordsSize(records map[string]string) int64 {
	var size int64
	for key, value := range records {
		rest := len(key) + len(value) + paxRecordFrame
		// The digits count themselves: one more when they carry the length to a power of ten.
		guess := rest + len(strconv.Itoa(rest))
		size += int64(rest + len(strconv.Itoa(guess)))
	}
	return size
}
