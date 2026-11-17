package usage

import "errors"

var (
	ErrRateLimited    = errors.New("rate_limited")
	ErrQuotaExceeded  = errors.New("quota_exceeded")
	ErrExpired        = errors.New("key_expired")
	ErrIPDenied       = errors.New("ip_denied")
	ErrScheduleDenied = errors.New("schedule_denied")
	ErrDeviceLimit    = errors.New("device_limit")
)

const (
	CodeRateLimited    = "rate_limited"
	CodeQuotaExceeded  = "quota_exceeded"
	CodeKeyExpired     = "key_expired"
	CodeIPDenied       = "ip_denied"
	CodeScheduleDenied = "schedule_denied"
	CodeDeviceLimit    = "device_limit"
)

func CodeOf(err error) string {
	switch {
	case errors.Is(err, ErrRateLimited):
		return CodeRateLimited
	case errors.Is(err, ErrQuotaExceeded):
		return CodeQuotaExceeded
	case errors.Is(err, ErrExpired):
		return CodeKeyExpired
	case errors.Is(err, ErrIPDenied):
		return CodeIPDenied
	case errors.Is(err, ErrScheduleDenied):
		return CodeScheduleDenied
	case errors.Is(err, ErrDeviceLimit):
		return CodeDeviceLimit
	default:
		return ""
	}
}
