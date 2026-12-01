package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/model"
	"gorm.io/gorm"
)

// persistGroupRatio 把内存中的 common.GroupRatio 持久化到 options 表。
//
// 原实现只改内存不写 options 表：重启后 model.InitOptionMap 会用 options
// 表的旧值覆盖内存，但 group_configs 表仍是新值，两处永久漂移，管理员
// 在后台改的折扣重启就丢。
//
// 注意 commission_rate 与 upgrade_threshold 不走 options 表、也不进内存
// map —— 它们只在充值回调里被读取（低频），每次直接查 group_configs，
// 从根本上避免这一类缓存漂移。
func persistGroupRatio() {
	if err := model.UpdateOption("GroupRatio", common.GroupRatio2JSONString()); err != nil {
		logger.SysError("failed to persist GroupRatio to options: " + err.Error())
	}
}

// validateGroupConfigRanges 校验 discount / commission_rate / upgrade_threshold 的取值范围。
// 返回空串表示通过。
func validateGroupConfigRanges(config *model.GroupConfig) string {
	// discount 是计费乘数：1.0 = 无折扣，0.5 = 五折，0 = 免费。
	// 任何 > 1 的值都会让该分组的所有请求被放大 N 倍，必须挡住。
	if config.Discount < 0 || config.Discount > 1 {
		return "discount must be between 0 and 1 (multiplier; 1 = no discount)."
	}
	// commission_rate 是返现比例。> 1 意味着返的比充的多，直接资金漏洞。
	if config.CommissionRate < 0 || config.CommissionRate > 1 {
		return "commission_rate must be between 0 and 1."
	}
	// 负门槛会让等级判定行为不可预期
	if config.UpgradeThreshold < 0 {
		return "upgrade_threshold must not be negative."
	}
	return ""
}

// groupConfigView 是返回给后台的等级配置。
//
// 席位这一列还不存在时（发布期间新版本的实例先于主节点启动），响应里不带 sub_user_seats，
// 而不是带一个 0：后台的表单如果是在加列之前打开的、加列之后才保存，带回来的 0 会被当成一次修改，
// 把主节点刚写入的默认席位清成 0。不带这个字段，保存时就是“没有提交”，不动这一列。
// （外层的同名字段优先于嵌入结构体里的；它是 nil 时整个字段不输出。）
type groupConfigView struct {
	model.GroupConfig
	SubUserSeats *int `json:"sub_user_seats,omitempty"`
}

// GetAllGroupConfigs 获取所有分组等级配置
func GetAllGroupConfigs(c *gin.Context) {
	// 先问表结构是否就绪，再读。反过来的话，读的时候席位这一列还不存在（读到的是 0）、读完正好就绪，
	// 响应里就会带着 0；后台的表单把它带回来保存，主节点刚写入的默认席位就被清成 0。
	// 只认确认过的就绪：探测出了错、按已经就绪处理的时候，这一列可能还不存在，而下面读的是整行，
	// 不会报错，读到的同样是 0。
	seatsAvailable := model.SubUserSchemaConfirmed()
	configs, err := model.GetAllGroupConfigs()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Failed to load group configs: " + err.Error(),
		})
		return
	}
	views := make([]groupConfigView, len(configs))
	for i := range configs {
		views[i].GroupConfig = configs[i]
		if seatsAvailable {
			views[i].SubUserSeats = &configs[i].SubUserSeats
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    views,
	})
}

// groupConfigRequest 是创建、保存等级配置的请求体。
// 席位单独接收（外层的同名字段优先于嵌入结构体里的）：要区分“没有提交”和“提交了 0”。
type groupConfigRequest struct {
	model.GroupConfig
	SubUserSeats *int `json:"sub_user_seats"`
}

// subUserSeatsToWrite 决定这次请求要不要写等级的子用户席位，返回 nil 表示不写。
//
// 没有提交、或者提交的值与已保存的相同，都不写：还没有更新的前端不带这个字段；
// 更新后的前端会把读到的值原样带回来，这时不应该因为这一列还不存在（发布期间）而保存失败，
// 也不应该因为库里的值超出范围（只可能来自直接改库）而改不了别的字段。
func subUserSeatsToWrite(submitted *int, stored int) (*int, string) {
	if submitted == nil || *submitted == stored {
		return nil, ""
	}
	if *submitted < 0 || *submitted > model.SubUserSeatsMax {
		return nil, fmt.Sprintf("sub_user_seats must be between 0 and %d.", model.SubUserSeatsMax)
	}
	return submitted, ""
}

// CreateGroupConfigHandler 创建分组等级配置
func CreateGroupConfigHandler(c *gin.Context) {
	var request groupConfigRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameters: " + err.Error(),
		})
		return
	}
	config := request.GroupConfig

	if config.GroupKey == "" || config.DisplayName == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "group_key and display_name are required.",
		})
		return
	}

	if msg := validateGroupConfigRanges(&config); msg != "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": msg,
		})
		return
	}
	// 新建的等级席位是 0。
	seats, msg := subUserSeatsToWrite(request.SubUserSeats, 0)
	if msg != "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": msg,
		})
		return
	}

	if err := model.CreateGroupConfig(&config, seats); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Failed to create group config: " + err.Error(),
		})
		return
	}

	// 同步内存并持久化到 options 表，两者缺一都会导致重启后配置漂移
	common.GroupRatio[config.GroupKey] = config.Discount
	persistGroupRatio()

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Created.",
	})
}

// UpdateGroupConfigHandler 更新分组等级配置
func UpdateGroupConfigHandler(c *gin.Context) {
	var request groupConfigRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameters: " + err.Error(),
		})
		return
	}
	config := request.GroupConfig

	if config.ID == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "id is required.",
		})
		return
	}

	if msg := validateGroupConfigRanges(&config); msg != "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": msg,
		})
		return
	}

	// 已保存的席位：用来判断这次请求是不是真的要改它。
	storedSeats := 0
	if request.SubUserSeats != nil {
		stored, err := model.GetGroupConfigByID(config.ID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "Failed to load group config: " + err.Error(),
			})
			return
		}
		if err == nil {
			storedSeats = stored.SubUserSeats
		}
	}
	seats, msg := subUserSeatsToWrite(request.SubUserSeats, storedSeats)
	if msg != "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": msg,
		})
		return
	}

	if err := model.UpdateGroupConfig(&config, seats); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Failed to update group config: " + err.Error(),
		})
		return
	}

	// 同步内存并持久化到 options 表
	common.GroupRatio[config.GroupKey] = config.Discount
	persistGroupRatio()

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Updated.",
	})
}

// DeleteGroupConfigHandler 删除分组等级配置
func DeleteGroupConfigHandler(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid id.",
		})
		return
	}

	// 先查询要删除的配置，以便同步清理内存
	config, err := model.GetGroupConfigByID(id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Group config not found.",
		})
		return
	}

	if err := model.DeleteGroupConfigByID(id); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Failed to delete group config: " + err.Error(),
		})
		return
	}

	// 同步内存并持久化到 options 表
	delete(common.GroupRatio, config.GroupKey)
	persistGroupRatio()

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Deleted.",
	})
}
