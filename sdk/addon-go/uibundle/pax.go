package uibundle

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// paxSize is the PAX record of an entry's size, which every reader reads alike only in
	// decimalDigits without a zero before them, as writers write it: Python's tarfile reads a
	// number of more than 4300 digits as 0, zeros before them counted, bsdtar drops the file
	// of one of more than 64 bytes, and archive/tar reads no size past 19 digits.
	paxSize       = "size"
	decimalDigits = "0123456789"
	// paxKeyBlanks are what GNU tar skips after a record's length besides the space POSIX
	// puts there: it reads "16  path=app.js" as the path, where the others read the key
	// " path" and drop it.
	paxKeyBlanks = " \t"
	// paxKeyMax bounds a record's key, so its length, the space, the key and "=" fit in the
	// 512 bytes bsdtar reads ahead for them: it drops a record whose key runs past those and
	// every record after it. The length takes at most 7 digits, as archive/tar reads at most a
	// mebibyte of records.
	paxKeyMax = 500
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
// read it alike. The key's length goes first: the reasons after it quote the key.
func paxRecordFault(key, value string) string {
	switch {
	case len(key) > paxKeyMax:
		return fmt.Sprintf("a PAX record key of %d bytes, past %d: bsdtar drops the record and every one after it", len(key), paxKeyMax)
	case strings.TrimLeft(key, paxKeyBlanks) != key:
		return fmt.Sprintf("its PAX record key %q starts with a blank: GNU tar skips blanks after the length and reads %q, archive/tar, bsdtar and Python's tarfile take the key as it is",
			key, strings.TrimLeft(key, paxKeyBlanks))
	case value == "":
		return fmt.Sprintf("its PAX record %q has no value: archive/tar keeps the header's field then, Python's tarfile and bsdtar take none", key)
	case key == paxSize && strings.Trim(value, decimalDigits) != "":
		return "its PAX record size holds more than decimal digits: archive/tar reads +44 as 44, bsdtar as 0"
	case key == paxSize && len(value) > 1 && value[0] == '0':
		return "its PAX record size has a zero before its digits: Python's tarfile reads a size of more than 4300 digits as 0 and bsdtar drops the file of one of more than 64 bytes, zeros counted"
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
