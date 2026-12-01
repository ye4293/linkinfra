package model

import (
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
)

// 令牌鉴权读的是 Redis 里缓存的“用户是否可用”。改了用户状态之后这份缓存要立即清掉，
// 否则被禁用或删除的用户的 API key 还能继续用一个同步周期，重新启用的用户也要等一个周期。
func TestUserStatusChangeTakesEffectImmediatelyWithCache(t *testing.T) {
	db := setupTestDB(t, &User{})
	fake := redistest.Use(t)

	newUser := func(id int, name string) *User {
		user := &User{Id: id, Username: name, Status: common.UserStatusEnabled, AccessToken: "at-" + name, AffCode: "aff-" + name}
		require.NoError(t, db.Create(user).Error)
		return user
	}
	enabled := func(id int) bool {
		ok, err := CacheIsUserEnabled(id)
		require.NoError(t, err)
		return ok
	}

	t.Run("禁用和重新启用", func(t *testing.T) {
		user := newUser(1, "toggle")
		require.True(t, enabled(user.Id))
		cached, ok := fake.Get("user_enabled:v2:1")
		require.True(t, ok, "第一次读取之后应当写入缓存")
		require.Equal(t, "1", cached)

		// 管理员在用户编辑页改状态走的是这条路径（controller.UpdateUser）。
		user.Status = common.UserStatusDisabled
		require.NoError(t, user.Update(false))
		require.False(t, enabled(user.Id), "禁用之后令牌应当立即被拒")

		user.Status = common.UserStatusEnabled
		require.NoError(t, user.Update(false))
		require.True(t, enabled(user.Id), "重新启用之后令牌应当立即可用")
	})

	t.Run("管理员的启用和禁用按钮", func(t *testing.T) {
		// controller.ManageUser 走的是这条路径。
		user := newUser(7, "manage")
		require.True(t, enabled(user.Id))
		require.NoError(t, UpdateUserStatusAndRole(user.Id, common.UserStatusDisabled, 0))
		require.False(t, enabled(user.Id), "禁用之后令牌应当立即被拒")
		require.NoError(t, UpdateUserStatusAndRole(user.Id, common.UserStatusEnabled, 0))
		require.True(t, enabled(user.Id), "重新启用之后令牌应当立即可用")

		// 缓存里留着过期的“不可用”（例如别的实例写入的旧值）时，再点一次启用可以把它清掉，
		// 即使库里的状态本来就是启用。
		fake.Set("user_enabled:v2:7", "0")
		require.False(t, enabled(user.Id))
		require.NoError(t, UpdateUserStatusAndRole(user.Id, common.UserStatusEnabled, 0))
		require.True(t, enabled(user.Id))

		// 只改角色不动状态缓存，也不改状态。
		require.NoError(t, UpdateUserStatusAndRole(user.Id, 0, common.RoleAdminUser))
		var stored User
		require.NoError(t, db.First(&stored, user.Id).Error)
		require.Equal(t, common.RoleAdminUser, stored.Role)
		require.Equal(t, common.UserStatusEnabled, stored.Status)
		_, ok := fake.Get("user_enabled:v2:7")
		require.True(t, ok, "只改角色时不应该清状态缓存")
	})

	t.Run("删除", func(t *testing.T) {
		user := newUser(2, "removed")
		require.True(t, enabled(user.Id))
		require.NoError(t, DeleteUserById(user.Id))
		require.False(t, enabled(user.Id), "删除之后令牌应当立即被拒")
	})

	t.Run("批量删除", func(t *testing.T) {
		first, second := newUser(3, "batch-a"), newUser(4, "batch-b")
		require.True(t, enabled(first.Id))
		require.True(t, enabled(second.Id))
		require.NoError(t, DeleteUsersByIds([]int{first.Id, second.Id}))
		require.False(t, enabled(first.Id))
		require.False(t, enabled(second.Id))
	})

	t.Run("不改状态的更新不影响别的用户的缓存", func(t *testing.T) {
		user, other := newUser(5, "rename"), newUser(6, "bystander")
		require.True(t, enabled(user.Id))
		require.True(t, enabled(other.Id))
		require.NoError(t, (&User{Id: user.Id, DisplayName: "renamed"}).Update(false))
		_, ok := fake.Get("user_enabled:v2:6")
		require.True(t, ok)
		require.True(t, enabled(user.Id))
	})
}
