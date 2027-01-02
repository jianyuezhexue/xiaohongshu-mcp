package xiaohongshu

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/stretchr/testify/require"
)

func TestVerificationSource(t *testing.T) {
	require.True(t, isVerificationURL("https://www.xiaohongshu.com/website-login/captcha?verifyType=124"))
	require.True(t, isVerificationURL("https://creator.xiaohongshu.com/website-login/captcha/confirm"))
	for _, raw := range []string{
		"https://www.xiaohongshu.com/website-login/?redirectPath=/website-login/captcha",
		"https://www.xiaohongshu.com.example.org/website-login/captcha",
		"https://www.xiaohongshu.com@evil.example/website-login/captcha",
		"http://www.xiaohongshu.com/website-login/captcha",
		"https://www.rednote.com/website-login/captcha",
		"https://www.xiaohongshu.com/website-login/captcha-other",
	} {
		require.False(t, isVerificationURL(raw), raw)
	}
}

func TestVerificationImageRequiresOneCode(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 540, 270))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	extract := func() string {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		return verificationPNG(buf.Bytes())
	}
	require.Empty(t, extract())
	code, err := qrcode.NewQRCodeWriter().EncodeWithoutHint("fixture", gozxing.BarcodeFormat_QR_CODE, 200, 200)
	require.NoError(t, err)
	draw.Draw(img, code.Bounds(), code, image.Point{}, draw.Src)
	require.NotEmpty(t, extract())
	draw.Draw(img, code.Bounds().Add(image.Pt(300, 50)), code, image.Point{}, draw.Src)
	require.Empty(t, extract())
}
