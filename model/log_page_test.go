package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLogPageBeforeCount(t *testing.T) {
	db := setupTestDB(t, &Log{})
	rows := []Log{
		{UserId: 1, CreatedAt: 10, ModelName: "m", Title: "hidden"},
		{UserId: 2, CreatedAt: 11, ModelName: "m"},
		{UserId: 1, CreatedAt: 12, ModelName: "m"},
		{UserId: 1, CreatedAt: 13, ModelName: "n"},
		{UserId: 1, CreatedAt: 14, ModelName: "m", ChannelId: 4},
		{UserId: 1, CreatedAt: 15, ModelName: "m"},
	}
	require.NoError(t, db.Create(&rows).Error)
	var queries int
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:countQueries", func(*gorm.DB) { queries++ }))
	userID := 1
	filter := LogListFilter{UserID: &userID, ModelName: "m", Start: 10, End: 14}
	get := func(page int, view string) LogPage {
		t.Helper()
		queries = 0
		result, err := QueryLogPage(context.Background(), filter, page, 2, view)
		require.NoError(t, err)
		if view != "" {
			require.Equal(t, 1, queries)
		}
		return result
	}
	first := get(1, "page")
	require.Nil(t, first.Total)
	require.True(t, first.HasMore)
	require.Len(t, first.List, 2)
	require.Equal(t, 5, first.List[0].Id)
	require.Equal(t, 3, first.List[1].Id)
	last := get(2, "page")
	require.Len(t, last.List, 1)
	require.Equal(t, 1, last.List[0].Id)
	require.Empty(t, last.List[0].Title)
	require.False(t, last.HasMore)
	require.EqualValues(t, 3, *last.Total)
	require.Nil(t, get(3, "page").Total)
	count := get(1, "count")
	require.Empty(t, count.List)
	require.EqualValues(t, 3, *count.Total)
	legacy := get(1, "")
	require.Equal(t, first.List, legacy.List)
	require.EqualValues(t, 3, *legacy.Total)
	filter.UserID = nil
	require.EqualValues(t, 4, *get(1, "count").Total)
	filter.Channel = 4
	require.EqualValues(t, 1, *get(1, "page").Total)
	require.EqualValues(t, 1, *get(1, "count").Total)
}
