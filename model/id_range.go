package model

import (
	"database/sql"

	"gorm.io/gorm"
)

// findMaxIdByTimestampGeneric 二分查找某张表中 created_at < timestamp 的最大 id。
// 返回值：
//   - id > 0：找到的最大 id
//   - id == 0, found == true：表不为空，但所有记录都 >= timestamp（即没有满足条件的记录）
//   - id == 0, found == false：表为空或查询出错
func findMaxIdByTimestampGeneric(db *gorm.DB, tableName string, timestamp int64) (id int64, found bool) {
	var nullableMinId, nullableMaxId sql.NullInt64
	if err := db.Table(tableName).Select("MIN(id)").Scan(&nullableMinId).Error; err != nil || !nullableMinId.Valid || nullableMinId.Int64 == 0 {
		return 0, false
	}
	if err := db.Table(tableName).Select("MAX(id)").Scan(&nullableMaxId).Error; err != nil || !nullableMaxId.Valid || nullableMaxId.Int64 == 0 {
		return 0, false
	}
	minId, maxId := nullableMinId.Int64, nullableMaxId.Int64

	// 边界快速判断：最小 id 的记录是否 >= timestamp
	var createdAt int64
	if err := db.Table(tableName).Select("created_at").Where("id = ?", minId).Scan(&createdAt).Error; err != nil {
		return 0, false
	}
	if createdAt >= timestamp {
		return 0, true // 表不为空，但所有记录都 >= timestamp
	}

	// 最大 id 的记录是否 < timestamp
	if err := db.Table(tableName).Select("created_at").Where("id = ?", maxId).Scan(&createdAt).Error; err != nil {
		return 0, false
	}
	if createdAt < timestamp {
		return maxId, true // 所有记录都 < timestamp
	}

	// 到这里已经确认：minId 这一行早于 timestamp，maxId 这一行不早于 timestamp。
	// 答案是 minId，或者两者之间更靠后的某一行；lo..hi 是还没有确认的 id 范围。
	//
	// 原先的写法从 0 开始记结果，并且在范围缩到只剩一个 id 时不再检查它：
	// 答案恰好是那一行时返回的是上一次确认的更小的 id，最极端时返回 0，
	// 被调用方理解成“没有更早的行”。表现为按时间筛选时，开始时间一侧多带出一行更早的记录，
	// 结束时间一侧漏掉范围内最新的一行。
	resultId := minId
	lo, hi := minId+1, maxId-1
	for i := 0; lo <= hi && i < 100; i++ {
		midId := lo + (hi-lo)/2
		var row struct {
			Id        int64
			CreatedAt int64
		}
		// 只在还没有确认的范围里找。id 不连续时 [midId, hi] 里可能一行也没有，
		// 不加上界的话会一直取到范围之外的同一行，在空洞里打转。
		err := db.Table(tableName).Select("id, created_at").Where("id >= ? AND id <= ?", midId, hi).Order("id asc").Limit(1).Scan(&row).Error
		if err != nil || row.Id == 0 {
			hi = midId - 1
			continue
		}
		if row.CreatedAt < timestamp {
			resultId = row.Id
			lo = row.Id + 1
		} else {
			hi = row.Id - 1
		}
	}
	return resultId, true
}

// applyTimestampIdRange 将时间戳范围转为主键 id 范围并应用到查询。
// startTimestamp: 查找 created_at >= startTimestamp 的记录 → id > maxId(created_at < startTimestamp)
// endTimestamp:   查找 created_at <= endTimestamp 的记录   → id <= maxId(created_at < endTimestamp+1)
// 传 0 表示不限制该方向。
func applyTimestampIdRange(tx *gorm.DB, db *gorm.DB, tableName string, startTimestamp, endTimestamp int64) *gorm.DB {
	if startTimestamp > 0 {
		startId, found := findMaxIdByTimestampGeneric(db, tableName, startTimestamp)
		if found && startId == 0 {
			// 所有记录都 >= startTimestamp，不需要加下界限制
		} else if found && startId > 0 {
			tx = tx.Where("id > ?", startId)
		}
		// !found (表为空/DB错误) → 不加限制，让查询自然返回空
	}
	if endTimestamp > 0 {
		endId, found := findMaxIdByTimestampGeneric(db, tableName, endTimestamp+1)
		if found && endId == 0 {
			// 所有记录都 >= endTimestamp+1，即所有记录的 created_at > endTimestamp
			// 应查出 0 条 → 加一个不可能满足的条件
			tx = tx.Where("1 = 0")
		} else if found && endId > 0 {
			tx = tx.Where("id <= ?", endId)
		}
		// !found (表为空/DB错误) → 不加限制
	}
	return tx
}
