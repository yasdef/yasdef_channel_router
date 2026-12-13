package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		out     string
		want    []Entry
		wantErr bool
	}{
		{
			name: "typical",
			out: `[{"pid":51200,"cwd":"/w","kind":"interactive","startedAt":1795339658876,` +
				`"sessionId":"s1","name":"reviewer","status":"waiting","waitingFor":"dialog open"}]`,
			want: []Entry{{
				PID: new(51200), SessionID: new("s1"), Name: new("reviewer"), Kind: new("interactive"),
				Status: new("waiting"), WaitingFor: new("dialog open"), StartedAt: new(int64(1795339658876)),
				Cwd: new("/w"),
			}},
		},
		{name: "no status", out: `[{"pid":1}]`, want: []Entry{{PID: new(1)}}},
		{
			name: "unknown values",
			out:  `[{"pid":1,"kind":"new_kind","status":"new_status","state":"new_state"}]`,
			want: []Entry{{PID: new(1), Kind: new("new_kind"), Status: new("new_status"), State: new("new_state")}},
		},
		{
			name: "background entry without pid beside a match",
			out:  `[{"id":"c0a4f8c5","kind":"background","state":"blocked"},{"pid":1}]`,
			want: []Entry{{Kind: new("background"), State: new("blocked")}, {PID: new(1)}},
		},
		{name: "empty list", out: `[]`, want: []Entry{}},
		{name: "broken JSON", out: `[{"pid":`, wantErr: true},
		{name: "no output", out: ``, wantErr: true},
		{name: "not a list", out: `{"pid":1}`, wantErr: true},
		{name: "one bad entry fails the whole list", out: `[{"pid":1},{"pid":"2"}]`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := parse([]byte(tt.out))
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFind(t *testing.T) {
	t.Parallel()

	s := Snapshot{Entries: []Entry{{Name: new("no pid")}, {PID: new(1), Name: new("one")}, {PID: new(2), Name: new("two")}}}
	tests := []struct {
		name     string
		pid      int
		wantName *string // nil: no match
	}{
		{"match", 2, new("two")},
		{"no match", 3, nil},
		{"zero never matches an entry without pid", 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := s.Find(tt.pid)
			assert.Equal(t, tt.wantName != nil, ok)
			assert.Equal(t, tt.wantName, got.Name)
		})
	}
}
