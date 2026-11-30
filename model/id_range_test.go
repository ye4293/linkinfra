package model

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// idRangeRow 是测试用的表：只有按时间找 id 范围时用到的两列。
type idRangeRow struct {
	Id        int64 `gorm:"primaryKey;autoIncrement:false"`
	CreatedAt int64
}

func (idRangeRow) TableName() string { return "id_range_rows" }

// expectedMaxIdBefore 逐行算出“created_at 早于 timestamp 的最大 id”。
func expectedMaxIdBefore(rows []idRangeRow, timestamp int64) (id int64, found bool) {
	if len(rows) == 0 {
		return 0, false
	}
	for _, row := range rows {
		if row.CreatedAt < timestamp && row.Id > id {
			id = row.Id
		}
	}
	return id, true
}

func countQueries(t *testing.T, db *gorm.DB) *int {
	t.Helper()
	count := 0
	name := fmt.Sprintf("test:count:%p", &count)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(name, func(*gorm.DB) { count++ }))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register(name, func(*gorm.DB) { count++ }))
	return &count
}

// 按时间找 id 范围：对每一个时间点，结果都应当是“早于这个时间的最后一行”。
// id 可以不连续（删过日志、插入失败都会留下空洞），同一秒可以有多行。
func TestFindMaxIdByTimestampMatchesScan(t *testing.T) {
	for seed := int64(1); seed <= 30; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			db := setupTestDB(t, &idRangeRow{})
			random := rand.New(rand.NewSource(seed))
			var rows []idRangeRow
			id, createdAt := int64(random.Intn(50)+1), int64(1000)
			for i := 0; i < random.Intn(40)+1; i++ {
				rows = append(rows, idRangeRow{Id: id, CreatedAt: createdAt})
				// 空洞有大有小；时间不减，有时同一秒有好几行。
				id += int64(1 + random.Intn(4)*random.Intn(30))
				createdAt += int64(random.Intn(3) * random.Intn(20))
			}
			require.NoError(t, db.Create(&rows).Error)

			first, last := rows[0].CreatedAt, rows[len(rows)-1].CreatedAt
			for timestamp := first - 2; timestamp <= last+2; timestamp++ {
				wantId, wantFound := expectedMaxIdBefore(rows, timestamp)
				gotId, gotFound := findMaxIdByTimestampGeneric(db, "id_range_rows", timestamp)
				require.Equal(t, wantFound, gotFound, "timestamp=%d", timestamp)
				require.Equal(t, wantId, gotId, "timestamp=%d rows=%v", timestamp, rows)
			}
		})
	}
}

// 最容易看出来的两种情况。
func TestFindMaxIdByTimestampBoundaries(t *testing.T) {
	db := setupTestDB(t, &idRangeRow{})
	// 空表。
	id, found := findMaxIdByTimestampGeneric(db, "id_range_rows", 100)
	require.False(t, found)
	require.Zero(t, id)

	// 只有两行，时间点落在它们中间：答案是第一行。
	require.NoError(t, db.Create(&[]idRangeRow{{Id: 1, CreatedAt: 100}, {Id: 2, CreatedAt: 200}}).Error)
	id, found = findMaxIdByTimestampGeneric(db, "id_range_rows", 150)
	require.True(t, found)
	require.EqualValues(t, 1, id)
	// 全部不早于、全部早于。
	id, found = findMaxIdByTimestampGeneric(db, "id_range_rows", 100)
	require.True(t, found)
	require.Zero(t, id)
	id, found = findMaxIdByTimestampGeneric(db, "id_range_rows", 201)
	require.True(t, found)
	require.EqualValues(t, 2, id)
}

// 按时间筛选：开始时间一侧不多带出更早的行，结束时间一侧不漏掉范围内最新的行。
func TestApplyTimestampIdRangeIsExact(t *testing.T) {
	db := setupTestDB(t, &idRangeRow{})
	var rows []idRangeRow
	for i := int64(1); i <= 9; i++ {
		rows = append(rows, idRangeRow{Id: i + 6, CreatedAt: i * 100})
	}
	require.NoError(t, db.Create(&rows).Error)
	selected := func(start, end int64) []int64 {
		t.Helper()
		ids := []int64{}
		tx := applyTimestampIdRange(db.Table("id_range_rows"), db, "id_range_rows", start, end)
		require.NoError(t, tx.Order("id").Pluck("id", &ids).Error)
		return ids
	}
	for start := int64(0); start <= 1000; start += 50 {
		for end := int64(0); end <= 1000; end += 50 {
			want := []int64{}
			for _, row := range rows {
				if (start == 0 || row.CreatedAt >= start) && (end == 0 || row.CreatedAt <= end) {
					want = append(want, row.Id)
				}
			}
			require.Equal(t, want, selected(start, end), "start=%d end=%d", start, end)
		}
	}
}

// 查找的代价是对数级的：id 中间有很大的空洞时也不会一直在空洞里打转。
func TestFindMaxIdByTimestampQueryCount(t *testing.T) {
	db := setupTestDB(t, &idRangeRow{})
	var rows []idRangeRow
	for i := int64(1); i <= 600; i++ {
		id := i
		if i > 300 {
			id += 1000000 // 中间一个很大的空洞
		}
		rows = append(rows, idRangeRow{Id: id, CreatedAt: i * 10})
	}
	require.NoError(t, db.CreateInBatches(&rows, 100).Error)
	queries := countQueries(t, db)
	for _, timestamp := range []int64{15, 2995, 3005, 3015, 5995} {
		*queries = 0
		wantId, _ := expectedMaxIdBefore(rows, timestamp)
		gotId, found := findMaxIdByTimestampGeneric(db, "id_range_rows", timestamp)
		require.True(t, found)
		require.Equal(t, wantId, gotId, "timestamp=%d", timestamp)
		require.LessOrEqual(t, *queries, 40, "timestamp=%d", timestamp)
	}
}
