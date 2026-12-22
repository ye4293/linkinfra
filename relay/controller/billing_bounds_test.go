package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/relay/constant"
	"github.com/stretchr/testify/require"
)

// 图片数量 n：负数会算出负的费用（结算时给用户加余额），超大会让乘法溢出。
func TestImageRequestRejectsOutOfRangeCount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for body, ok := range map[string]bool{
		`{"model":"dall-e-3","prompt":"x","n":-5}`:            false,
		`{"model":"dall-e-3","prompt":"x","n":1000000000000}`: false,
		`{"model":"dall-e-3","prompt":"x","n":101}`:           false,
		`{"model":"dall-e-3","prompt":"x","n":3}`:             true,
		`{"model":"dall-e-3","prompt":"x"}`:                   true,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		_, err := getImageRequest(c, constant.RelayModeImagesGenerations)
		require.Equal(t, ok, err == nil, "%s: err=%v", body, err)
	}
}

func TestImageCountFromRequest(t *testing.T) {
	cases := []struct {
		req      map[string]interface{}
		readNest bool
		want     int
	}{
		{map[string]interface{}{"n": 1.0, "parameters": map[string]interface{}{"n": 4.0}}, true, 4}, // 按大的计费
		{map[string]interface{}{"n": 1.0, "parameters": map[string]interface{}{"n": 4.0}}, false, 1},
		{map[string]interface{}{"n": -3.0}, false, 1},
		{map[string]interface{}{"n": 1e12}, false, MaxImageCount},
		{map[string]interface{}{"parameters": map[string]interface{}{"n": -9.0}}, true, 1},
		{map[string]interface{}{}, true, 4},
	}
	for i, c := range cases {
		require.Equal(t, c.want, imageCountFromRequest(c.req, 4, c.readNest), "case %d", i)
	}
}

// 视频时长：负数或超大的值不能算出负的或天价的费用。
func TestVideoDurationBounds(t *testing.T) {
	require.Equal(t, 10.0, getDurationSeconds(-30.0, true))
	require.Equal(t, 10.0, getDurationSeconds(1e9, true))
	require.Equal(t, 5.0, getDurationSeconds(5.0, true))
}
