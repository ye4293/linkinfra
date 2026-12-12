package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAudioDurationPricingOptionsAndCatalog(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	previousPrices, previousOptions := common.AudioDurationPricesJSON(), config.OptionMap
	previousRatios, previousFixed := common.ModelRatio, common.ModelPrice
	t.Cleanup(func() {
		require.NoError(t, common.UpdateAudioDurationPrices(previousPrices))
		config.OptionMap, common.ModelRatio, common.ModelPrice = previousOptions, previousRatios, previousFixed
	})
	config.OptionMap = map[string]string{}
	common.ModelRatio = map[string]float64{"gpt-transcribe": 30}
	common.ModelPrice = map[string]float64{"gpt-transcribe": 1}
	for _, input := range []string{`{"gpt-transcribe":0.0045,"another-model":0.006}`, `{"gpt-transcribe":0,"another-model":0.006}`} {
		body, err := json.Marshal(model.Option{Key: common.AudioDurationPricesOption, Value: input})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/option", bytes.NewReader(body))
		UpdateOption(ctx)
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.True(t, result.Success, w.Body.String())
		var stored model.Option
		require.NoError(t, db.First(&stored, "key = ?", common.AudioDurationPricesOption).Error)
		assert.JSONEq(t, input, stored.Value)
		price, ok := common.GetAudioDurationPrice("gpt-transcribe")
		require.True(t, ok)
		assert.Equal(t, 0.006, common.GetAudioDurationPrices()["another-model"])
		w = httptest.NewRecorder()
		ctx, _ = gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing?keyword=gpt-transcribe", nil)
		GetModelPrices(ctx)
		var catalog struct {
			Data struct {
				List []ModelPriceInfo `json:"list"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &catalog))
		require.Len(t, catalog.Data.List, 1)
		entry := catalog.Data.List[0]
		assert.Equal(t, "duration", entry.PriceType)
		require.NotNil(t, entry.DurationPricePerMinute)
		assert.Equal(t, price, *entry.DurationPricePerMinute)
		assert.Zero(t, entry.FixedPrice)
		assert.Zero(t, entry.InputPrice)
	}
	require.Error(t, model.UpdateOption(common.AudioDurationPricesOption, `{"gpt-transcribe":null}`))
	price, enabled := common.GetAudioDurationPrice("gpt-transcribe")
	assert.True(t, enabled)
	assert.Zero(t, price)
}

func TestAudioDurationConcurrentModelUpdates(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	previousPrices, previousOptions := common.AudioDurationPricesJSON(), config.OptionMap
	t.Cleanup(func() {
		require.NoError(t, common.UpdateAudioDurationPrices(previousPrices))
		config.OptionMap = previousOptions
	})
	config.OptionMap = map[string]string{}
	require.NoError(t, common.UpdateAudioDurationPrices(`{"existing":0.01}`))
	var wg sync.WaitGroup
	errors := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			price := float64(i) / 1000
			errors <- model.UpdateAudioDurationPriceEntries([]model.AudioDurationPriceUpdate{{ModelName: fmt.Sprintf("audio-%d", i), DurationPricePerMinute: &price}})
		}(i)
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	prices := common.GetAudioDurationPrices()
	require.Len(t, prices, 21)
	assert.Equal(t, 0.01, prices["existing"])
	for i := 0; i < 20; i++ {
		assert.Equal(t, float64(i)/1000, prices[fmt.Sprintf("audio-%d", i)])
	}
	var stored model.Option
	require.NoError(t, db.First(&stored, "key = ?", common.AudioDurationPricesOption).Error)
	assert.JSONEq(t, common.AudioDurationPricesJSON(), stored.Value)
}

func TestAudioDurationPricingModelEndpoints(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	previousPrices, previousOptions := common.AudioDurationPricesJSON(), config.OptionMap
	t.Cleanup(func() {
		require.NoError(t, common.UpdateAudioDurationPrices(previousPrices))
		config.OptionMap = previousOptions
	})
	config.OptionMap = map[string]string{}
	require.NoError(t, common.UpdateAudioDurationPrices(`{"existing":0.01}`))

	request := func(handler gin.HandlerFunc, body string, success bool) {
		t.Helper()
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/pricing/model", bytes.NewBufferString(body))
		handler(ctx)
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, success, result.Success, w.Body.String())
	}
	request(UpdateModelRatio, `{"model_name":"whisper-1","duration_price_per_minute":0.006}`, true)
	assert.Equal(t, map[string]float64{"existing": 0.01, "whisper-1": 0.006}, common.GetAudioDurationPrices())
	request(BatchUpdateModelRatio, `{"models":[{"model_name":"whisper-1","duration_price_per_minute":0},{"model_name":"custom-transcribe","duration_price_per_minute":0.0045}]}`, true)
	assert.Equal(t, 0.0, common.GetAudioDurationPrices()["whisper-1"])
	assert.Equal(t, 0.0045, common.GetAudioDurationPrices()["custom-transcribe"])
	for _, body := range []string{
		`{"model_name":"whisper-1","duration_price_per_minute":-1}`,
		`{"model_name":" whisper-1","duration_price_per_minute":0.006}`,
		`{"model_name":"whisper-1","duration_price_per_minute":0.006,"remove_duration_price":true}`,
		`{"model_name":"whisper-1","duration_price_per_minute":"0.006"}`,
		`{"model_name":"whisper-1","duration_price_per_minute":1e999}`,
	} {
		request(UpdateModelRatio, body, false)
	}
	request(BatchUpdateModelRatio, `{"models":[{"model_name":"existing","duration_price_per_minute":1},{"model_name":"whisper-1","duration_price_per_minute":-1}]}`, false)
	assert.Equal(t, 0.01, common.GetAudioDurationPrices()["existing"])
	request(UpdateModelRatio, `{"model_name":"whisper-1"}`, true)
	price, exists := common.GetAudioDurationPrice("whisper-1")
	assert.True(t, exists)
	assert.Zero(t, price)
	request(UpdateModelRatio, `{"model_name":"whisper-1","remove_duration_price":true}`, true)
	_, exists = common.GetAudioDurationPrice("whisper-1")
	assert.False(t, exists)
	var stored model.Option
	require.NoError(t, db.First(&stored, "key = ?", common.AudioDurationPricesOption).Error)
	assert.JSONEq(t, `{"existing":0.01,"custom-transcribe":0.0045}`, stored.Value)

	// 数据库写入失败时不得先修改运行中的价格。
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	request(UpdateModelRatio, `{"model_name":"existing","duration_price_per_minute":10}`, false)
	assert.Equal(t, 0.01, common.GetAudioDurationPrices()["existing"])
}

func TestContextPricingEditorRoundTrip(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	old := config.OptionMap
	config.OptionMap = map[string]string{}
	t.Cleanup(func() { config.OptionMap = old; _ = common.LoadContextPricing("{}") })
	save := func(body string, want bool) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("PUT", "/api/pricing/context", bytes.NewBufferString(body))
		UpdateContextPricing(c)
		var result struct {
			Success bool
			Data    string
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, want, result.Success, w.Body.String())
		if want {
			var stored model.Option
			require.NoError(t, db.First(&stored, &model.Option{Key: common.ContextPricingOption}).Error)
			require.JSONEq(t, stored.Value, result.Data)
		}
	}
	const initial = `{"tiers":[{"after":272000,"input":2,"output":1.5}]}`
	const edited = `{"tiers":[{"after":100000,"input":1.25,"output":1.5},{"after":272000,"input":2,"output":1.5}],"write_12h_ratio":0}`
	const request = `{"model_name":"gpt-6.3-astra","previous":` + initial + `,"pricing":` + edited + `}`
	save(request, true)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest("GET", "/api/pricing/models?keyword=gpt-6.3-astra", nil)
	GetModelPrices(ctx)
	var catalog struct {
		Data struct{ List []ModelPriceInfo }
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &catalog))
	require.Len(t, catalog.Data.List, 1)
	item := catalog.Data.List[0]
	require.NotNil(t, item.ContextPricing)
	require.Len(t, item.ContextPricing.Tiers, 2)
	require.Equal(t, 1.25, *item.EffectiveCacheWriteRatio)
	require.Zero(t, *item.ContextPricing.Write12h)
	save(request, false)
	save(`{"model_name":"gpt-6.3-astra","previous":`+edited+`,"pricing":{"tiers":[{"after":-1,"input":1,"output":1}]}}`, false)
	info := publicContextPricing("gpt-6.3-astra")
	require.Len(t, info.Tiers, 2)
	require.Zero(t, *info.Write12h)
	save(`{"model_name":"gpt-6.3-astra","previous":`+edited+`,"remove":true}`, true)
	require.Nil(t, publicContextPricing("gpt-6.3-astra"))
	require.NotNil(t, publicContextPricing("gemini-3.1-pro-preview"))
}
