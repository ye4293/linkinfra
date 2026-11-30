package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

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

// GetSubUsers 列出自己名下的子用户，同时返回席位和余额的合计。
// 查询参数：page、pagesize、keyword（匹配用户名和显示名）、status（1 启用，2 禁用）。
func GetSubUsers(c *gin.Context) {
	parentId := c.GetInt("id")
	page, err := strconv.Atoi(c.Query("page"))
	if err != nil || page < 1 {
		page = 1
	}
	pageSize, err := strconv.Atoi(c.Query("pagesize"))
	if err != nil || pageSize <= 0 {
		pageSize = subUserDefaultPageSize
	}
	if pageSize > subUserMaxPageSize {
		pageSize = subUserMaxPageSize
	}
	status, _ := strconv.Atoi(c.Query("status"))
	keyword := strings.TrimSpace(c.Query("keyword"))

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
}

// CreateSubUser 在席位以内创建一个子用户。
func CreateSubUser(c *gin.Context) {
	var request createSubUserRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		subUserInvalidParameter(c)
		return
	}
	member, err := model.CreateSubUser(c.GetInt("id"), request.Username, request.Password, request.DisplayName)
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

// ManageSubUser 启用或禁用子用户。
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
