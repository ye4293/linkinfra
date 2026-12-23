package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/auditlog"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/middleware"
	"github.com/songquanpeng/one-api/model"
)

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func Login(c *gin.Context) {
	if !config.PasswordLoginEnabled {
		c.JSON(http.StatusOK, gin.H{
			"message": "The administrator has turned off password login",
			"success": false,
		})
		return
	}
	var loginRequest LoginRequest
	err := json.NewDecoder(c.Request.Body).Decode(&loginRequest)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": "Invalid parameter",
			"success": false,
		})
		return
	}
	username := loginRequest.Username
	password := loginRequest.Password
	if username == "" || password == "" {
		c.JSON(http.StatusOK, gin.H{
			"message": "Invalid parameter",
			"success": false,
		})
		return
	}
	user := model.User{
		Username: username,
		Password: password,
	}
	err = user.ValidateAndFill()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": err.Error(),
			"success": false,
		})
		return
	}
	setupLogin(&user, c)
}

func setupLogin(user *model.User, c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	challenge, err := model.BeginMFALogin(user)
	if err != nil {
		mfaFailure(c, err)
		return
	}
	if challenge != "" {
		// 尚未完成登录，不签发会话、管理令牌或第三方登录证明。
		auditlog.SetActor(c, user.Id, user.Username, user.Role)
		auditlog.SetAction(c, "auth.login_challenge")
		c.JSON(http.StatusOK, gin.H{"success": false, "code": "mfa_required", "challenge": challenge})
		return
	}
	finishLogin(user, c, "")
}

func finishLogin(user *model.User, c *gin.Context, recoveryProof string) {
	// 登录请求没有登录态，审计记录的操作者在这里确定。
	auditlog.SetActor(c, user.Id, user.Username, user.Role)
	c.Header("Cache-Control", "no-store")
	c.Set("id", user.Id)
	c.Set("username", user.Username)
	c.Set("role", user.Role)
	session := sessions.Default(c)
	session.Clear()
	session.Set("id", user.Id)
	session.Set("username", user.Username)
	session.Set("role", user.Role)
	session.Set("sid", helper.GetUUID())
	session.Set("login_time", helper.GetTimestamp())
	session.Set(model.SessionKeyTokenTag, user.CredentialTag())
	if err := session.Save(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Unable to save session"})
		return
	}
	// 席位设置照实带上，免得响应里出现一个含义是“没有席位”的 0；
	// 表结构还没有就绪时（库里还没有这一列）按“按等级”返回，与其他读用户的接口一致。
	seats := user.SubUserSeats
	if !model.SubUserSchemaReady() {
		seats = model.SubUserSeatsFollowTier
	}
	cleanUser := model.User{
		Id:          user.Id,
		Username:    user.Username,
		DisplayName: user.DisplayName,
		Role:        user.Role,
		Status:      user.Status,
		AccessToken: user.AccessToken,
		// 所属主用户的 id（主用户自己是 0）。前端据此区分子用户：子用户没有充值和邀请的入口。
		// 它在创建时确定、之后不变，可以放进登录后的会话里。
		ParentId:     user.ParentId,
		SubUserSeats: seats,
	}
	var proof string
	if user.Password == "" {
		proof, _ = model.SignSecurityProof("oauth-login", user.CredentialTag())
	}
	response := gin.H{"success": true, "message": "", "data": cleanUser, "login_proof": proof}
	if recoveryProof != "" {
		response["recovery_proof"] = recoveryProof
	}
	c.JSON(http.StatusOK, response)
}

func clearLoginCookie(c *gin.Context) {
	session := sessions.Default(c)
	if session.Get("id") != nil {
		session.Clear()
		_ = session.Save()
	}
}

func Logout(c *gin.Context) {
	session := sessions.Default(c)
	if id, ok := session.Get("id").(int); ok {
		username, _ := session.Get("username").(string)
		role, _ := session.Get("role").(int)
		auditlog.SetActor(c, id, username, role)
	}
	session.Clear()
	err := session.Save()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": err.Error(),
			"success": false,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "",
		"success": true,
	})
}

func Register(c *gin.Context) {
	if !config.RegisterEnabled {
		c.JSON(http.StatusOK, gin.H{
			"message": "The administrator has closed new user registration",
			"success": false,
		})
		return
	}
	if !config.PasswordRegisterEnabled {
		c.JSON(http.StatusOK, gin.H{
			"message": "The administrator has turned off registration through password. Please use third-party account verification to register.",
			"success": false,
		})
		return
	}
	var user model.User
	err := json.NewDecoder(c.Request.Body).Decode(&user)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	if err := common.Validate.Struct(&user); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Input is illegal " + err.Error(),
		})
		return
	}
	user.Email = strings.TrimSpace(user.Email)
	if msg := validateRegistrationEmail(user.Email); msg != "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": msg})
		return
	}
	if strings.TrimSpace(user.VerificationCode) == "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Please enter your email verification code."})
		return
	}
	// 不依赖可被旧配置关闭的开关；验证成功即原子消费，避免并发重放。
	if !common.ConsumeVerificationCodeWithKey(user.Email, user.VerificationCode, common.EmailVerificationPurpose) {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "The verification code is invalid or has expired. Please request a new code."})
		return
	}
	if model.IsEmailAlreadyTaken(user.Email) {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "This email address is already in use or is currently unavailable."})
		return
	}
	affCode := user.AffCode // this code is the inviter's code, not the user's own code
	inviterId, _ := model.GetUserIdByAffCode(affCode)
	cleanUser := model.User{
		Username:    user.Username,
		Password:    user.Password,
		DisplayName: user.Username,
		Email:       user.Email,
		InviterId:   inviterId,
		AccessToken: helper.GetUUID(),
	}
	if err := cleanUser.Insert(inviterId); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func GetAllUsers(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	if page < 0 {
		page = 0
	}
	pagesize, _ := strconv.Atoi(c.Query("pagesize"))
	currentPage := page
	users, total, err := model.GetCurrentPageUsersAndCount(page, pagesize)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	hideAccessTokens(users...)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"list":        users,
			"currentPage": currentPage,
			"pageSize":    pagesize,
			"total":       total,
		},
	})
	return
}

func SearchUsers(c *gin.Context) {
	keyword := c.Query("keyword")
	pageStr := c.Query("page")
	pageSizeStr := c.Query("pagesize")
	statusStr := c.Query("status") // 获取状态参数

	page, err := strconv.Atoi(pageStr)
	if err != nil || page < 1 {
		page = 1
	}

	pagesize, err := strconv.Atoi(pageSizeStr)
	if err != nil || pagesize <= 0 {
		pagesize = 10
	}

	var status *int
	if statusStr != "" {
		statusInt, err := strconv.Atoi(statusStr)
		if err == nil && (statusInt == 1 || statusInt == 2) {
			status = &statusInt
		}
	}

	currentPage := page
	users, total, err := model.SearchUsersAndCount(keyword, page, pagesize, status) // 将状态参数传递给函数
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	hideAccessTokens(users...)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"list":        users,
			"currentPage": currentPage,
			"pageSize":    pagesize,
			"total":       total,
		},
	})
	return
}

// hideAccessTokens 清掉管理接口返回的用户里的 access token。
//
// access token 永久有效、可以直接通过 AdminAuth / RootAuth。原先只在调用方用个人访问令牌时才清，
// 管理员用登录会话查用户列表就能拿到所有人（包括 root）的 token，直接升级成 root。
// 用户自己的 token 只在登录和重新生成时返回。
func hideAccessTokens(users ...*model.User) {
	for _, user := range users {
		if user != nil {
			user.AccessToken = ""
		}
	}
}

func GetUser(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	myRole := c.GetInt("role")
	if myRole <= user.Role && myRole != common.RoleRootUser {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Do not have the right to obtain information about users of the same level or higher",
		})
		return
	}
	// 编辑表单会把读到的整个对象带回 UpdateUser。access token 本身不再返回，改带它的指纹，
	// UpdateUser 据此判断打开表单之后 token 是否被换过（见 accessTokenChangedSinceLoaded）。
	tokenTag := model.SessionTokenTag(user.AccessToken)
	if middleware.UsingPersonalAccessToken(c) {
		tokenTag = ""
	}
	hideAccessTokens(user)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": struct {
			*model.User
			BillingTagDiscounts model.BillingTagDiscounts `json:"billing_tag_discounts"`
			AccessTokenTag      string                    `json:"access_token_tag"`
		}{user, user.BillingTagDiscounts(), tokenTag},
	})
	return
}

// func GetUserDashboard(c *gin.Context) {
// 	id := c.GetInt("id")
// 	now := time.Now()
// 	startOfDay := now.Truncate(24*time.Hour).AddDate(0, 0, -6).Unix()
// 	endOfDay := now.Truncate(24 * time.Hour).Add(24*time.Hour - time.Second).Unix()

// 	dashboards, err := model.SearchLogsByDayAndModel(id, int(startOfDay), int(endOfDay))
// 	if err != nil {
// 		c.JSON(http.StatusOK, gin.H{
// 			"success": false,
// 			"message": "无法获取统计信息",
// 			"data":    nil,
// 		})
// 		return
// 	}
// 	c.JSON(http.StatusOK, gin.H{
// 		"success": true,
// 		"message": "",
// 		"data":    dashboards,
// 	})
// 	return
// }

func GenerateAccessToken(c *gin.Context) {
	// 只写 access_token 一列。原先是读出整行、改掉 access token 再整行写回，
	// 读和写之间变化的余额和用量会被读到的旧值覆盖。
	accessToken, err := model.RegenerateUserAccessToken(c.GetInt("id"))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	clearLoginCookie(c)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    accessToken,
	})
	return
}

func GetAffCode(c *gin.Context) {
	id := c.GetInt("id")
	user, err := model.GetUserById(id, true)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if user.AffCode == "" {
		// 生成并只写 aff_code 一列，不把读到的整行写回去（见 model.EnsureUserAffCode）。
		affCode, err := model.EnsureUserAffCode(user.Id)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
		user.AffCode = affCode
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    user.AffCode,
	})
	return
}

func GetSelf(c *gin.Context) {
	id := c.GetInt("id")
	user, err := model.GetUserById(id, false)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	// 兜底生成 aff_code：老用户在 aff_code 生成逻辑加入前注册，该字段为空。
	// 与 GetAffCode 一致——空则生成并落库，保证 /api/user/self 返回的 user
	// 一定有邀请码（InviteCard 等前端依赖此字段拼 referral link，否则空显示 Loading）。
	// 子用户除外：它们没有邀请码，也不能当邀请人。
	if user.AffCode == "" && user.ParentId == 0 {
		if affCode, affErr := model.EnsureUserAffCode(user.Id); affErr == nil {
			user.AffCode = affCode
		}
	}
	user.AccessToken = ""
	self := selfProfile{User: user}
	if user.ParentId != 0 {
		// 子用户按主用户的等级计价，这里返回的也是主用户的分组，不是它自己行上的那个。
		if group, groupErr := model.GetUserGroup(user.Id); groupErr == nil && group != "" {
			user.Group = group
		}
	} else {
		// 席位只影响界面上是否显示成员管理的入口，查不到时按没有席位、没有成员返回，不让整个接口失败。
		if seats, seatsErr := model.EffectiveSubUserSeats(user); seatsErr == nil {
			self.SubUserSeatLimit = seats
		} else {
			logger.Error(c.Request.Context(), "failed to load sub-user seats: "+seatsErr.Error())
		}
		if used, usedErr := model.CountSubUsers(user.Id); usedErr == nil {
			self.SubUserSeatsUsed = used
		} else {
			logger.Error(c.Request.Context(), "failed to count sub-users: "+usedErr.Error())
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    self,
	})
	return
}

// selfProfile 是 GET /api/user/self 返回的内容：用户自己的资料，加上席位数和已用的席位数。
type selfProfile struct {
	*model.User
	// SubUserSeatLimit 是当前生效的子用户席位数（管理员单独设置的优先，否则按等级）。
	// User 里的 sub_user_seats 是管理员单独设置的原始值，-1 表示没有设置。
	SubUserSeatLimit int `json:"sub_user_seat_limit"`
	// SubUserSeatsUsed 是名下没有删除的子用户数。席位数可以比它小（管理员调低之后），
	// 前端只要两者有一个大于 0 就显示成员管理的入口。子用户自己看到的是 0。
	SubUserSeatsUsed int `json:"sub_user_seats_used"`
}

// accessTokenChangedSinceLoaded 判断管理员打开编辑表单之后，用户的 access token 是否被换过
// （例如主用户重置了子用户的密码）。新版表单带回的是 GetUser 返回的指纹，旧版表单带回的是 token 本身。
func accessTokenChangedSinceLoaded(submittedToken, submittedTag, current string) bool {
	if submittedTag != "" && submittedTag != model.SessionTokenTag(current) {
		return true
	}
	return submittedToken != "" && submittedToken != current
}

func validateProfileChanges(user *model.User) error {
	if user.Password == "" {
		return common.Validate.StructExcept(user, "Password")
	}
	return common.Validate.Struct(user)
}

func UpdateUser(c *gin.Context) {
	var updatedUser model.User
	request := struct {
		*model.User
		Discounts      json.RawMessage `json:"billing_tag_discounts"`
		AccessTokenTag string          `json:"access_token_tag"`
	}{User: &updatedUser}
	body, err := io.ReadAll(c.Request.Body)
	if err == nil {
		err = json.NewDecoder(bytes.NewReader(body)).Decode(&request)
	}
	if err != nil || updatedUser.Id == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	// sub_user_seats（子用户席位）在省略或提交 null 时保持原值。
	// quota_delta（按差额改余额）不在 model.User 里，从请求体里单独取；提交了它就不再用 quota。
	seatsSubmitted := false
	deltaSubmitted, deltaValid := false, true
	var quotaDelta int64
	var submitted map[string]json.RawMessage
	if json.NewDecoder(bytes.NewReader(body)).Decode(&submitted) == nil {
		for key, value := range submitted {
			if string(bytes.TrimSpace(value)) == "null" {
				continue
			}
			switch {
			case strings.EqualFold(key, "channel_ratios"):
				c.JSON(http.StatusOK, gin.H{"success": false, "message": "Use billing_tag_discounts to update billing tag discounts."})
				return
			case strings.EqualFold(key, "sub_user_seats"):
				seatsSubmitted = true
			case strings.EqualFold(key, "quota_delta"):
				deltaSubmitted = true
				if json.Unmarshal(value, &quotaDelta) != nil {
					deltaValid = false
				}
			}
		}
	}
	if middleware.UsingPersonalAccessToken(c) {
		// 仅允许修改普通用户的显示名、分组、席位和额度。拒绝未识别或变体字段。
		if json.Unmarshal(body, &submitted) != nil {
			middleware.RequirePrimaryCredential(c)
			return
		}
		for field := range submitted {
			switch field {
			case "id", "display_name", "group", "quota_delta", "sub_user_seats", "billing_tag_discounts":
			default:
				middleware.RequirePrimaryCredential(c)
				return
			}
		}
	}
	if !deltaValid {
		// 不是整数的差额：整个请求不处理，不能当成 0 悄悄放过。
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	if deltaSubmitted {
		// 余额只按差额改（在其他字段保存之后，见下面）。结构体里的 quota 清掉，
		// 下面按非零字段更新时就不会再把它整个覆盖进去。
		updatedUser.Quota = 0
	}
	// 下面的 Update 按结构体里的非零字段更新。这两个字段永远不随它写：
	//   - parent_id（所属主用户）只在创建子用户时确定，任何接口都不能改；
	//   - sub_user_seats 有改动时在下面单独校验、单独写（0 是合法值，按非零字段更新写不进去）。
	// 后台的表单会把读到的整个用户对象带回来，所以这里一律清零，不看提交的是什么。
	// 提交的席位先记下来：不是整数的值在上面解析请求体时已经被拒绝了。
	submittedSeats := updatedUser.SubUserSeats
	updatedUser.ParentId = 0
	updatedUser.SubUserSeats = 0
	if err := validateProfileChanges(&updatedUser); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid input: " + err.Error(),
		})
		return
	}
	originUser, err := model.GetUserById(updatedUser.Id, false)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if middleware.UsingPersonalAccessToken(c) && originUser.Role >= common.RoleAdminUser {
		middleware.RequirePrimaryCredential(c)
		return
	}
	myRole := c.GetInt("role")
	if myRole <= originUser.Role && myRole != common.RoleRootUser {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Cannot update a user with equal or higher permissions.",
		})
		return
	}
	if myRole <= updatedUser.Role && myRole != common.RoleRootUser {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Cannot promote a user to a role equal to or higher than your own.",
		})
		return
	}
	if middleware.UsingPersonalAccessToken(c) &&
		(updatedUser.Password != "" || updatedUser.AccessToken != "" || updatedUser.Email != "" ||
			updatedUser.GitHubId != "" || updatedUser.GoogleId != "") {
		middleware.RequirePrimaryCredential(c)
		return
	}
	// 省略或传 null 时保留已有设置；空对象清空折扣。
	var discounts model.BillingTagDiscounts
	if request.Discounts != nil {
		if err := json.Unmarshal(request.Discounts, &discounts); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "billing_tag_discounts must map tags to numbers."})
			return
		}
	}
	discountsChanged := discounts != nil && !maps.Equal(discounts, originUser.BillingTagDiscounts())
	if discountsChanged {
		encoded, err := model.EncodeBillingTagDiscounts(discounts)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
			return
		}
		// 空对象也有非零存储值，和其他用户字段在同一条 UPDATE 中保存。
		updatedUser.BillingTagDiscountConfig = encoded
	}
	// 席位：提交了并且与已保存的不同才算修改。表单原样带回读到的值时不写这一列，
	// 发布期间这一列还不存在时（读到的是 0）也就不会因此保存失败。
	seatsChanged := seatsSubmitted && submittedSeats != originUser.SubUserSeats
	groupChanged := updatedUser.Group != "" && updatedUser.Group != originUser.Group
	if originUser.ParentId != 0 {
		// 子用户：等级分组和渠道折扣跟随主用户，不能单独改；不能有席位；不能当管理员。
		// 已经删除的不能再改；状态和 access token 不从这里写（见 ErrSubUserChangedSinceLoaded）。
		var denied error
		switch {
		case originUser.Status == common.UserStatusDeleted:
			denied = model.ErrSubUserRemoved
		case updatedUser.Status != 0 && updatedUser.Status != originUser.Status,
			accessTokenChangedSinceLoaded(updatedUser.AccessToken, request.AccessTokenTag, originUser.AccessToken):
			denied = model.ErrSubUserChangedSinceLoaded
		case updatedUser.Role > common.RoleCommonUser:
			denied = model.ErrSubUserCannotBeAdmin
		case groupChanged || discountsChanged:
			denied = model.ErrSubUserInheritsBilling
		case seatsChanged:
			denied = model.ErrSubUserHasNoSeats
		}
		if denied != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": denied.Error(),
			})
			return
		}
		// 带回来的值与库里的相同，才会走到这里。仍然不让它们参与下面的写入：上面的比较和写入之间
		// 主用户的操作可能正好落进来，那时再把读到的旧值写回去就又撤销了它。
		updatedUser.Status = 0
	}
	// access token 不能通过这个接口设置：管理员把别人的 token 设成自己知道的值，就能一直冒充对方。
	// 换 token 只走用户自己的重新生成（或重置密码）。
	updatedUser.AccessToken = ""
	if seatsChanged {
		// 先检查席位：检查不过时，这次保存的其他字段也不生效。写入放在其他字段保存成功之后（见下）：
		// 先写席位的话，后面的保存失败时（例如用户名重复）接口报的是失败，席位却已经改掉了。
		if err := model.ValidateUserSubUserSeats(submittedSeats); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	}
	updatePassword := updatedUser.Password != ""
	// 子用户：只在它还没有被删除时才写（上面的判断看的是刚才读到的那一行，主用户的删除可能正好落在这之间）。
	update := updatedUser.Update
	if originUser.ParentId != 0 {
		update = updatedUser.UpdateUnlessRemoved
	}
	err = update(updatePassword)
	if discountsChanged {
		model.InvalidateBillingTagDiscountCache(updatedUser.Id)
	}
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if groupChanged {
		// 新的分组立即用于计价（原来要等分组缓存过期）；名下的子用户跟着主用户走。
		model.OnUserGroupChanged(updatedUser.Id, updatedUser.Group)
	}
	// 整个覆盖的旧写法：按非零字段更新，0 写不进去。没有写进去的时候不记这条日志
	// （原来提交 0 时余额没有变，日志却写着“改成了 $0”）。
	if updatedUser.Quota != 0 && originUser.Quota != updatedUser.Quota {
		model.RecordLog(originUser.Id, model.LogTypeManage, fmt.Sprintf("Admin changed user quota from %s to %s", common.LogQuota(originUser.Quota), common.LogQuota(updatedUser.Quota)))
	}
	if seatsChanged {
		if err := model.SetUserSubUserSeats(originUser.Id, submittedSeats); err != nil {
			logger.Error(c.Request.Context(), "failed to update sub-user seats: "+err.Error())
			message := "The other changes were saved, but the team seats could not be updated. Please reload and try again."
			if deltaSubmitted {
				// 余额的差额排在席位之后，这时还没有动：说清楚，免得重新加载之后以为它已经加过了。
				message = "The other changes were saved, but the team seats could not be updated and the balance was not adjusted. Please reload and try again."
			}
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": message,
			})
			return
		}
	}
	if deltaSubmitted {
		// 按差额改余额：不覆盖这期间发生的充值、扣费和划拨；扣减最多扣到 0。
		before, after, err := model.AdjustUserQuota(originUser.Id, quotaDelta)
		if err != nil {
			logger.Error(c.Request.Context(), "failed to adjust user quota: "+err.Error())
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "The other changes were saved, but the balance could not be adjusted. Please reload and try again.",
			})
			return
		}
		if after != before {
			sign := "+"
			applied := after - before
			if applied < 0 {
				sign, applied = "-", -applied
			}
			model.RecordLog(originUser.Id, model.LogTypeManage, fmt.Sprintf("Admin adjusted user quota by %s%s (from %s to %s)",
				sign, common.LogQuota(applied), common.LogQuota(before), common.LogQuota(after)))
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			// quota 是调整之后的余额，quota_delta 是实际改动的差额（扣减被截到 0 时比提交的小）。
			"data": gin.H{"quota": after, "quota_delta": after - before},
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func UpdateSelf(c *gin.Context) {
	// body, err := io.ReadAll(c.Request.Body)
	// logger.SysLog(fmt.Sprintf("body:%s", string(body)))
	var user model.User
	request := struct {
		*model.User
		// 改密码时必须带上当前密码：只拿到 access token（或一个已登录的会话）的人不能顺手把密码改掉、
		// 把账号据为己有。
		OriginalPassword string `json:"original_password"`
	}{User: &user}
	err := json.NewDecoder(c.Request.Body).Decode(&request)
	if err != nil {
		logger.Info(c.Request.Context(), fmt.Sprintf("err:%s", err))
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	if middleware.UsingPersonalAccessToken(c) && user.Username != "" && user.Username != c.GetString("username") {
		middleware.RequirePrimaryCredential(c)
		return
	}
	if err := validateProfileChanges(&user); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid input: " + err.Error(),
		})
		return
	}

	cleanUser := model.User{
		Id:                  c.GetInt("id"),
		Username:            user.Username,
		Password:            user.Password,
		DisplayName:         user.DisplayName,
		UserRemindThreshold: user.UserRemindThreshold,
	}
	updatePassword := user.Password != ""
	if updatePassword && middleware.UsingPersonalAccessToken(c) {
		middleware.RequirePrimaryCredential(c)
		return
	}
	// 模型层在保存密码时一并轮换令牌，所有终端重新登录。
	if updatePassword {
		if !middleware.RequireMFAIfEnabled(c) {
			return
		}
		if err := model.VerifyCurrentPassword(c.GetInt("id"), request.OriginalPassword); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	}
	update := cleanUser.Update
	// 子用户（鉴权中间件把所属主用户的 id 放在上下文的 parent_id 里，主用户是 0）。
	if c.GetInt("parent_id") != 0 {
		if user.Username != "" && user.Username != c.GetString("username") {
			// 改用户名时，新的用户名要符合创建子用户时的规则，主要是不能带 @：登录时用户名和邮箱填在
			// 同一个输入框里，先按用户名查，用户名长得像别人的邮箱的话，那个人就不能用邮箱登录了。
			username, err := model.NormalizeSubUserUsername(user.Username)
			if err != nil {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": err.Error(),
				})
				return
			}
			cleanUser.Username = username
		}
		// 只在它还没有被主用户删除时才写（删除可能正好发生在鉴权之后）。
		update = cleanUser.UpdateUnlessRemoved
	}
	if err := update(updatePassword); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if updatePassword {
		clearLoginCookie(c)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func BatchDelteUser(c *gin.Context) {
	var request struct {
		Ids []int `json:"ids"`
	}

	if err := c.BindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid request body",
		})
		return
	}
	if len(request.Ids) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "No IDs provided for deletion",
		})
		return
	}
	myRole := c.GetInt("role")

	// 对于每个ID，检查当前用户是否有权限删除
	for _, id := range request.Ids {
		originUser, err := model.GetUserById(id, false)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
		if myRole <= originUser.Role {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "Cannot delete a user with equal or higher permissions.",
			})
			return
		}
	}

	// 如果所有检查都通过，则执行批量删除
	err := model.DeleteUsersByIds(request.Ids)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "User deleted.",
	})
}

func DeleteUser(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	originUser, err := model.GetUserById(id, false)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if middleware.UsingPersonalAccessToken(c) && originUser.Role >= common.RoleAdminUser {
		middleware.RequirePrimaryCredential(c)
		return
	}
	myRole := c.GetInt("role")
	if myRole <= originUser.Role {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Cannot delete a user with equal or higher permissions.",
		})
		return
	}
	err = model.DeleteUserById(id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func DeleteSelf(c *gin.Context) {
	id := c.GetInt("id")
	user, _ := model.GetUserById(id, false)

	if user.Role == common.RoleRootUser {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Cannot delete a super admin account.",
		})
		return
	}

	err := model.DeleteUserById(id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func CreateUser(c *gin.Context) {
	var user model.User
	err := json.NewDecoder(c.Request.Body).Decode(&user)
	if err != nil || user.Username == "" || user.Password == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	if err := common.Validate.Struct(&user); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid input: " + err.Error(),
		})
		return
	}
	if user.DisplayName == "" {
		user.DisplayName = user.Username
	}
	myRole := c.GetInt("role")
	if user.Role >= myRole {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Cannot create a user with a role equal to or higher than your own.",
		})
		return
	}
	// Even for admin users, we cannot fully trust them!
	cleanUser := model.User{
		Username:    user.Username,
		Password:    user.Password,
		DisplayName: user.DisplayName,
	}
	if err := cleanUser.Insert(0); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

type ManageRequest struct {
	Username string `json:"username"`
	Action   string `json:"action"`
}

// ManageUser Only admin user can do this
func ManageUser(c *gin.Context) {
	var req ManageRequest
	err := json.NewDecoder(c.Request.Body).Decode(&req)

	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	user := model.User{
		Username: req.Username,
	}
	// Fill attributes
	model.DB.Where(&user).First(&user)
	if user.Id == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "User not found.",
		})
		return
	}
	myRole := c.GetInt("role")
	if myRole <= user.Role && myRole != common.RoleRootUser {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Cannot update a user with equal or higher permissions.",
		})
		return
	}
	if user.ParentId != 0 && user.Status == common.UserStatusDeleted {
		// 已经删除的子用户不能再启用、禁用、升降级，也不用再删一次：删除不能撤销。
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": model.ErrSubUserRemoved.Error(),
		})
		return
	}
	// 启用、禁用、升降级只写状态或角色一列（0 表示这一项不写）。user 是上面读出来的整行，
	// 把它整行写回去会用读到的旧值覆盖这期间变化的余额和用量。
	statusToWrite, roleToWrite := 0, 0
	switch req.Action {
	case "disable":
		user.Status = common.UserStatusDisabled
		if user.Role == common.RoleRootUser {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "Cannot disable a super admin.",
			})
			return
		}
		statusToWrite = user.Status
	case "enable":
		user.Status = common.UserStatusEnabled
		statusToWrite = user.Status
	case "delete":
		if user.Role == common.RoleRootUser {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "Cannot delete a super admin.",
			})
			return
		}
		if err := user.Delete(); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "promote":
		if myRole != common.RoleRootUser {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "Admins cannot promote other users to admin.",
			})
			return
		}
		if user.Role >= common.RoleAdminUser {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "User is already an admin.",
			})
			return
		}
		if user.ParentId != 0 {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": model.ErrSubUserCannotBeAdmin.Error(),
			})
			return
		}
		user.Role = common.RoleAdminUser
		roleToWrite = user.Role
	case "demote":
		if user.Role == common.RoleRootUser {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "Cannot demote a super admin.",
			})
			return
		}
		if user.Role == common.RoleCommonUser {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "User is already a regular user.",
			})
			return
		}
		user.Role = common.RoleCommonUser
		roleToWrite = user.Role
	}

	// 删除已经在上面写过库；不认识的操作两项都是 0，什么也不写。
	// 子用户：只在它还没有被删除时才写（主用户的删除可能正好落在上面读出它之后）。
	write := model.UpdateUserStatusAndRole
	if user.ParentId != 0 {
		write = model.UpdateUserStatusAndRoleUnlessRemoved
	}
	if err := write(user.Id, statusToWrite, roleToWrite); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	clearUser := model.User{
		Role:   user.Role,
		Status: user.Status,
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    clearUser,
	})
	return
}

func EmailBind(c *gin.Context) {
	email := strings.TrimSpace(c.Query("email"))
	code := c.Query("code")
	if !common.ConsumeVerificationCodeWithKey(email, code, common.EmailVerificationPurpose) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "The verification code is invalid or has expired. Please request a new code.",
		})
		return
	}
	if model.IsEmailAlreadyTaken(email) {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "This email address is already in use or is currently unavailable."})
		return
	}
	// 只写 email 一列，不把读到的整行写回去。
	if err := model.UpdateUserEmail(c.GetInt("id"), email); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	// 角色是鉴权中间件刚从库里读出来的。
	if c.GetInt("role") == common.RoleRootUser {
		config.RootUserEmail = email
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Your email address has been linked successfully.",
	})
	return
}

type topUpRequest struct {
	Key string `json:"key"`
}

func TopUp(c *gin.Context) {
	req := topUpRequest{}
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	id := c.GetInt("id")
	quota, err := model.Redeem(req.Key, id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    quota,
	})
	return
}
