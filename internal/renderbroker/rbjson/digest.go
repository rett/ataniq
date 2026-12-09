package rbjson

import (
	"crypto/sha256"
	"encoding/hex"
)

// ByteDigest hashes raw bytes, including arbitrary non-JSON data.
func ByteDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// BodyDigest hashes the canonical encoding of the complete body.
func BodyDigest(wire []byte) (string, error) {
	preimage, err := Canonicalize(wire)
	if err != nil {
		return "", err
	}
	return ByteDigest(preimage), nil
}

// RecordDigest hashes the signing preimage of a record.
func RecordDigest(wire []byte) (string, error) {
	preimage, err := RecordBytes(wire)
	if err != nil {
		return "", err
	}
	return ByteDigest(preimage), nil
}
