package controller

import (
	"net/http"
	"strconv"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/model"
)

// orderLock 是一个订单号的锁。refs 是正拿着它、或者正在等它的协程数，由 orderLocksMu 保护。
type orderLock struct {
	mu   sync.Mutex
	refs int
}

var (
	orderLocksMu sync.Mutex
	orderLocks   = map[string]*orderLock{}
)

// LockOrder 让同一个订单号的回调在本进程里一个接一个地处理。必须与 UnlockOrder 成对使用。
//
// 表里的锁只在没有人拿着、也没有人在等的时候才删掉。原来的写法是解锁之后立刻把锁从表里删掉：
// 同一个订单的三个以上回调重叠时（Stripe 重发、几次部分退款的事件挤在一起），还在等的协程拿到的是一把
// 已经不在表里的锁，轮到它解锁时要么找不到（锁永远不放，后面的请求永远卡住），要么解掉别人刚建的那一把
// （两个回调同时处理同一个订单；对一把没有锁上的锁解锁会让整个进程退出）。
func LockOrder(tradeNo string) {
	orderLocksMu.Lock()
	lock := orderLocks[tradeNo]
	if lock == nil {
		lock = &orderLock{}
		orderLocks[tradeNo] = lock
	}
	lock.refs++
	orderLocksMu.Unlock()
	lock.mu.Lock()
}

func UnlockOrder(tradeNo string) {
	orderLocksMu.Lock()
	lock := orderLocks[tradeNo]
	if lock != nil {
		lock.refs--
		if lock.refs == 0 {
			delete(orderLocks, tradeNo)
		}
	}
	orderLocksMu.Unlock()
	if lock != nil {
		lock.mu.Unlock()
	}
}

func CompleteTopUp(c *gin.Context) {
	role := c.GetInt("role")
	if role < common.RoleAdminUser {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Only admins can manually complete orders."})
		return
	}

	var req struct {
		TradeNo string `json:"trade_no"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.TradeNo == "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Order number is required."})
		return
	}

	LockOrder(req.TradeNo)
	defer UnlockOrder(req.TradeNo)

	opId := c.GetInt("id")
	meta := model.TopUpManualCompleteMeta{
		Source:         "manual_complete",
		OperatorUserId: opId,
		OperatorUsername: c.GetString("username"),
		CompletedAt:    helper.GetTimestamp(),
	}
	
	err := model.CompleteTopUpOrderManual(req.TradeNo, meta)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Order completed."})
}

func GetUserTopUps(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(c.Query("pagesize"))
	if pageSize <= 0 {
		pageSize = 10
	}
	tradeNo := c.Query("trade_no")

	userId := c.GetInt("id")
	role := c.GetInt("role")
	queryUserId := userId
	if role >= common.RoleAdminUser {
		queryUserId = 0
	}

	topups, total, err := model.SearchTopUps(queryUserId, tradeNo, page, pageSize)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"list":        topups,
			"currentPage": page,
			"pageSize":    pageSize,
			"total":       total,
		},
	})
}
