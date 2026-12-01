package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// UpdateUnlessRemoved 没有 id 时拒绝。主键是零值时 GORM 不把它放进条件里，“没有删除”这个条件又让
// “没有条件的 UPDATE”的保护不起作用，这条语句会改到所有没有删除的用户。
func TestUpdateUnlessRemovedRequiresId(t *testing.T) {
	db := newSubUserTestDB(t)
	addTestUser(t, db, 1, "alice")
	addTestUser(t, db, 2, "bob")
	before := allUserRows(t, db)

	require.EqualError(t, (&User{DisplayName: "Everyone"}).UpdateUnlessRemoved(false), "id is required")
	require.EqualError(t, (&User{DisplayName: "Everyone", Password: "new-password-1"}).UpdateUnlessRemoved(true), "id is required")
	require.Equal(t, before, allUserRows(t, db))

	// 带着 id 时照常只改这一行。
	require.NoError(t, (&User{Id: 2, DisplayName: "Bob"}).UpdateUnlessRemoved(false))
	require.Equal(t, "alice", reloadTestUser(t, db, 1).DisplayName)
	require.Equal(t, "Bob", reloadTestUser(t, db, 2).DisplayName)
}
