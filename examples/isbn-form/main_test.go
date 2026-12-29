package main

import "testing"

func TestISBN13Validator(t *testing.T) {
	for _, isbn := range []string{"9783548372570", "978-3-548-37257-0"} {
		if err := isbn13Validator(isbn); err != nil {
			t.Errorf("rejected %q: %v", isbn, err)
		}
	}

	// The Arabic-Indic zero occupies two bytes, making this 12-digit input 13 bytes long.
	const shortISBN = "97800000000\u0660"
	if err := isbn13Validator(shortISBN); err == nil {
		t.Errorf("accepted a 12-digit ISBN: %q", shortISBN)
	}
}
