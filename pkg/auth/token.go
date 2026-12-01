package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/alirezaopmc/promux/internal/fsutil"
	"github.com/alirezaopmc/promux/internal/timeutil"
)

type RawTokenData map[string]any

func ReadTokenData(tokenPath string) (RawTokenData, error) {
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		return nil, err
	}

	var raw RawTokenData
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func extractTokenField(tokenData RawTokenData, key string) string {
	if tokenData == nil {
		return ""
	}
	if tok, ok := tokenData["token"].(map[string]any); ok {
		if val, ok := tok[key].(string); ok {
			return val
		}
	}
	if val, ok := tokenData[key].(string); ok {
		return val
	}
	return ""
}

func ExtractAccessToken(tokenData RawTokenData) string {
	return extractTokenField(tokenData, "access_token")
}

func ExtractRefreshToken(tokenData RawTokenData) string {
	return extractTokenField(tokenData, "refresh_token")
}

func ExtractExpiry(tokenData RawTokenData) string {
	return extractTokenField(tokenData, "expiry")
}

func ParseTokenExpiry(expiryStr string) (time.Time, bool) {
	return timeutil.ParseISO(expiryStr)
}

func IsTokenExpired(tokenData RawTokenData, bufferSeconds int) bool {
	if tokenData == nil {
		return true
	}
	expStr := ExtractExpiry(tokenData)
	expTime, ok := ParseTokenExpiry(expStr)
	if !ok {
		return true
	}

	threshold := time.Now().UTC().Add(time.Duration(bufferSeconds) * time.Second)
	return threshold.After(expTime) || threshold.Equal(expTime)
}

func AtomicCopyToken(src, dst string) error {
	return fsutil.CopyFileAtomic(src, dst)
}

func SyncActiveTokens(src, dst string) error {
	return syncActiveTokens(src, dst, false)
}

func syncActiveTokens(src, dst string, allowExpiryRegression bool) error {
	srcData, err := ReadTokenData(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("failed to read source token %s: %w", src, err)
	}

	dstData, err := ReadTokenData(dst)
	if err == nil {
		srcRef := ExtractRefreshToken(srcData)
		dstRef := ExtractRefreshToken(dstData)
		if srcRef != "" && dstRef != "" && srcRef != dstRef {
			return nil
		}
		if ExtractAccessToken(srcData) == "" && ExtractAccessToken(dstData) != "" {
			return nil
		}
		if !allowExpiryRegression {
			srcExp, srcExpOK := ParseTokenExpiry(ExtractExpiry(srcData))
			dstExp, dstExpOK := ParseTokenExpiry(ExtractExpiry(dstData))
			if ExtractAccessToken(dstData) != "" && dstExpOK {
				if !srcExpOK || !srcExp.After(dstExp) {
					return nil
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to read destination token %s: %w", dst, err)
	}

	return AtomicCopyToken(src, dst)
}
