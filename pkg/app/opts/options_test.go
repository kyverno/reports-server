package opts

import (
	"testing"
	"time"
)

func TestValidateAPIServiceReconcileInterval(t *testing.T) {
	tests := []struct {
		name     string
		interval time.Duration
		wantErr  bool
	}{
		{name: "default", interval: 10 * time.Second},
		{name: "zero", interval: 0, wantErr: true},
		{name: "negative", interval: -time.Second, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := &Options{APIServiceReconcileInterval: tc.interval}
			if got := len(o.validate()) > 0; got != tc.wantErr {
				t.Errorf("validate() with interval %s returned errors = %v, want %v", tc.interval, got, tc.wantErr)
			}
		})
	}
}
