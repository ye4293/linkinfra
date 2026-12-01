package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/model"
)

// 子用户（界面上叫“团队成员”）的管理接口，都在 /api/sub-user 下，只有主用户可以调用
// （路由上挂了 middleware.MainAccountOnly）。
//
// 当前主用户的 id 取自鉴权中间件写进上下文的 "id"。所有操作都把它作为归属条件带进 SQL，
// 只能作用在自己名下的子用户上；不属于自己的 id 一律按“找不到”处理。

const (
	subUserDefaultPageSize = 10
	subUserMaxPageSize     = 100
)

// subUserFail 把错误写成响应。能直接给用户看的错误（model.SubUserError）原样返回；
// 其余的（数据库出错等）记日志，只给一个笼统的提示，不把内部细节带出去。
func subUserFail(c *gin.Context, err error) {
	message := "The operation failed, please try again later."
	var known *model.SubUserError
	if errors.As(err, &known) {
		message = known.Error()
	} else {
		logger.Error(c.Request.Context(), "sub-user operation failed: "+err.Error())
	}
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"message": message,
	})
}

func subUserInvalidParameter(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": false,
		"message": "Invalid parameter",
	})
}

func subUserSuccess(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
}

// subUserPaging 读分页参数：不合法的页码退回第 1 页，不合法的每页条数退回默认值，每页最多 subUserMaxPageSize 条。
func subUserPaging(c *gin.Context) (page int, pageSize int) {
	page, err := strconv.Atoi(c.Query("page"))
	if err != nil || page < 1 {
		page = 1
	}
	pageSize, err = strconv.Atoi(c.Query("pagesize"))
	if err != nil || pageSize <= 0 {
		pageSize = subUserDefaultPageSize
	}
	if pageSize > subUserMaxPageSize {
		pageSize = subUserMaxPageSize
	}
	return page, pageSize
}

// GetSubUsers 列出自己名下的子用户，同时返回席位和余额的合计。
// 查询参数：page、pagesize、keyword（匹配用户名和显示名）、status（1 启用，2 禁用）。
func GetSubUsers(c *gin.Context) {
	parentId := c.GetInt("id")
	page, pageSize := subUserPaging(c)
	status, _ := strconv.Atoi(c.Query("status"))
	keyword := strings.TrimSpace(c.Query("keyword"))

	// 先清算：子用户的欠款记到主用户头上，已删除子用户剩下的余额回到主用户，
	// 这样页面上看到的余额就是清算之后的。失败只记日志，不影响列表本身。
	if err := model.SettleSubUserDebts(parentId); err != nil {
		logger.Error(c.Request.Context(), "failed to settle sub-user balances: "+err.Error())
	}

	summary, err := model.GetSubUserSummary(parentId)
	if err != nil {
		subUserFail(c, err)
		return
	}
	list, total, err := model.ListSubUsers(parentId, keyword, status, page, pageSize)
	if errors.Is(err, model.ErrSubUserNotReady) {
		// 表结构还没有准备好（发布期间）：这时不可能有子用户，返回空列表，页面照常显示。
		list, total, err = []model.SubUserView{}, 0, nil
	}
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, gin.H{
		"list":        list,
		"currentPage": page,
		"pageSize":    pageSize,
		"total":       total,
		"summary":     summary,
	})
}

// GetSubUser 返回自己名下的一个子用户。
func GetSubUser(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		subUserFail(c, model.ErrSubUserNotFound)
		return
	}
	member, err := model.GetSubUser(c.GetInt("id"), id)
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, member)
}

type createSubUserRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	// Quota 是创建时同时划拨的额度，不填或 0 表示不划拨。
	Quota int64 `json:"quota"`
}

// CreateSubUser 在席位以内创建一个子用户，可以同时划拨一笔余额。
func CreateSubUser(c *gin.Context) {
	var request createSubUserRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		subUserInvalidParameter(c)
		return
	}
	member, err := model.CreateSubUser(c.GetInt("id"), request.Username, request.Password, request.DisplayName, request.Quota)
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, member)
}

type updateSubUserRequest struct {
	Id int `json:"id"`
	// 没有提交或者是 null 的项不改。
	DisplayName *string `json:"display_name"`
	Password    *string `json:"password"`
}

// UpdateSubUser 修改子用户的显示名、重置密码。
func UpdateSubUser(c *gin.Context) {
	var request updateSubUserRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		subUserInvalidParameter(c)
		return
	}
	member, err := model.UpdateSubUser(c.GetInt("id"), request.Id, request.DisplayName, request.Password)
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, member)
}

type manageSubUserRequest struct {
	Id     int    `json:"id"`
	Action string `json:"action"`
}

// ManageSubUser 启用、禁用或删除子用户。
//
// 启用和禁用返回操作之后的子用户；删除返回删除之前的子用户、随删除归到主用户的额度
// 和主用户之后的余额（model.SubUserDeleteResult）。
func ManageSubUser(c *gin.Context) {
	var request manageSubUserRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		subUserInvalidParameter(c)
		return
	}
	var status int
	switch request.Action {
	case "enable":
		status = common.UserStatusEnabled
	case "disable":
		status = common.UserStatusDisabled
	case "delete":
		result, err := model.DeleteSubUser(c.GetInt("id"), request.Id)
		if err != nil {
			subUserFail(c, err)
			return
		}
		subUserSuccess(c, result)
		return
	default:
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Unsupported action.",
		})
		return
	}
	member, err := model.SetSubUserStatus(c.GetInt("id"), request.Id, status)
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, member)
}

type subUserQuotaRequest struct {
	Id     int    `json:"id"`
	Action string `json:"action"`
	// Quota 是额度单位的整数（不是美元）。
	Quota int64 `json:"quota"`
	// All 只用于回收：收回这个子用户当前的全部余额，忽略 Quota。
	All bool `json:"all"`
}

// ChangeSubUserQuota 把自己的余额划拨给子用户（allocate），或者从子用户收回（reclaim）。
func ChangeSubUserQuota(c *gin.Context) {
	var request subUserQuotaRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		subUserInvalidParameter(c)
		return
	}
	parentId := c.GetInt("id")
	var result *model.SubUserTransferResult
	var err error
	switch request.Action {
	case "allocate":
		if request.All {
			// “全部”只对回收有意义。划拨全部余额不是一个应该被顺手触发的操作。
			subUserInvalidParameter(c)
			return
		}
		result, err = model.AllocateSubUserQuota(parentId, request.Id, request.Quota)
	case "reclaim":
		result, err = model.ReclaimSubUserQuota(parentId, request.Id, request.Quota, request.All)
	default:
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Unsupported action.",
		})
		return
	}
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, result)
}

// GetSubUserTransfers 列出自己和子用户之间的余额流水，新的在前。
// 查询参数：page、pagesize、user_id（子用户）、type、start_timestamp、end_timestamp。
func GetSubUserTransfers(c *gin.Context) {
	page, pageSize := subUserPaging(c)
	subUserId, _ := strconv.Atoi(c.Query("user_id"))
	transferType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	list, total, err := model.ListSubUserTransfers(c.GetInt("id"), subUserId, transferType, startTimestamp, endTimestamp, page, pageSize)
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, gin.H{
		"list":        list,
		"currentPage": page,
		"pageSize":    pageSize,
		"total":       total,
	})
}

// subUserLogMaxRangeSeconds 是一次查全部子用户的日志时，时间范围最长多少秒（31 天）。
const subUserLogMaxRangeSeconds = 31 * 24 * 3600

// subUserLogQuery 解析子用户日志接口的查询参数，返回要查的子用户 id 和筛选条件。
// 筛选项与用户查自己的日志（/api/log/self）相同，另外可以用 user_id 指定一个子用户。
func subUserLogQuery(c *gin.Context) ([]int, model.SubUserLogFilter, error) {
	var filter model.SubUserLogFilter
	subUserId := 0
	if raw := c.Query("user_id"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			return nil, filter, model.ErrSubUserNotFound
		}
		subUserId = id
	}
	filter.LogType, _ = strconv.Atoi(c.Query("type"))
	filter.StartTimestamp, _ = strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	filter.EndTimestamp, _ = strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	filter.ModelName = c.Query("model_name")
	filter.TokenName = c.Query("token_name")
	filter.XRequestId = c.Query("x_request_id")
	filter.XResponseId = c.Query("x_response_id")
	if subUserId == 0 {
		// 查全部子用户是拿一组 user_id 加排序去查一张很大的表，必须有时间范围兜底：
		// 没有给开始时间时只查结束时间（没给就是现在）之前的 24 小时，范围最长 31 天。
		// 查单个子用户时没有这个限制，与用户查自己的日志一样。
		if filter.EndTimestamp <= 0 {
			filter.EndTimestamp = time.Now().Unix()
		}
		if filter.StartTimestamp <= 0 {
			filter.StartTimestamp = filter.EndTimestamp - 24*3600
		}
		if filter.EndTimestamp-filter.StartTimestamp > subUserLogMaxRangeSeconds {
			return nil, filter, model.ErrSubUserLogRangeTooLong
		}
	}
	userIds, err := model.SubUserIdsForLogs(c.GetInt("id"), subUserId)
	return userIds, filter, err
}

// GetSubUserLogs 查看子用户的调用日志，新的在前。不传 user_id 时是全部子用户。
// 包括已删除的子用户；看不到自己的日志（那是 /api/log/self）。
func GetSubUserLogs(c *gin.Context) {
	page, pageSize := subUserPaging(c)
	userIds, filter, err := subUserLogQuery(c)
	if err != nil {
		subUserFail(c, err)
		return
	}
	logs, total, err := model.GetSubUserLogsAndCount(userIds, filter, page, pageSize)
	if err != nil {
		subUserFail(c, err)
		return
	}
	// 与用户查自己的日志时一样处理：去掉渠道链路和计费标签，补上来源名。
	stripAdminInfoFromLogs(logs)
	model.FillLogSources(logs)
	subUserSuccess(c, gin.H{
		"list":        logs,
		"currentPage": page,
		"pageSize":    pageSize,
		"total":       total,
	})
}

// GetSubUserLogsStat 返回同样筛选条件下子用户消费的额度合计。
func GetSubUserLogsStat(c *gin.Context) {
	userIds, filter, err := subUserLogQuery(c)
	if err != nil {
		subUserFail(c, err)
		return
	}
	quota, err := model.SumSubUserUsedQuota(userIds, filter)
	if err != nil {
		subUserFail(c, err)
		return
	}
	subUserSuccess(c, gin.H{"quota": quota})
}
