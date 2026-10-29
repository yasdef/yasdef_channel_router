package router

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryRejectsDuplicateID(t *testing.T) {
	t.Parallel()

	reg := newRegistry()
	first := &channel{id: "a"}
	require.NoError(t, reg.register(first))
	require.ErrorIs(t, reg.register(&channel{id: "a"}), errChannelIDInUse)

	got, ok := reg.get("a")
	require.True(t, ok)
	assert.Same(t, first, got)
}

func TestRegistryRemove(t *testing.T) {
	t.Parallel()

	reg := newRegistry()
	old := &channel{id: "a"}
	require.NoError(t, reg.register(old))
	reg.remove(old)
	_, ok := reg.get("a")
	require.False(t, ok)

	newer := &channel{id: "a"}
	require.NoError(t, reg.register(newer), "the ID is free again")
	reg.remove(old) // a stale cleanup
	got, ok := reg.get("a")
	require.True(t, ok)
	assert.Same(t, newer, got)
}

func TestRegistryListOldestFirst(t *testing.T) {
	t.Parallel()

	reg := newRegistry()
	for _, id := range []string{"c", "a", "b"} {
		require.NoError(t, reg.register(&channel{id: id}))
	}

	var ids []string
	for _, ch := range reg.list() {
		ids = append(ids, ch.id)
	}
	assert.Equal(t, []string{"c", "a", "b"}, ids)
	assert.Equal(t, 3, reg.len())
}
