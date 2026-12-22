package silero

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// makeWAV собирает корректный PCM WAV 16 бит моно с заданной длительностью.
func makeWAV(sampleRate, seconds int) []byte {
	samples := sampleRate * seconds
	dataSize := samples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], 1) // моно
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	return buf
}

func TestNormalizeURL(t *testing.T) {
	cases := []struct {
		in, want string
		wantErr  bool
	}{
		{"http://silero:5000", "http://silero:5000", false},
		{"  http://silero:5000/  ", "http://silero:5000", false},
		{"https://speech.example.com/api/", "https://speech.example.com/api", false},
		{"", "", false},
		{"silero:5000", "", true},
		{"ftp://silero", "", true},
		{"http://", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeURL(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeURL(%q): ожидалась ошибка", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeURL(%q): неожиданная ошибка %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeURL(%q) = %q, ожидалось %q", tc.in, got, tc.want)
		}
	}
}

func TestHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Errorf("путь /, получен %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"status":"work"}`))
	}))
	defer srv.Close()

	if err := New(srv.URL).Health(context.Background()); err != nil {
		t.Fatalf("Health: %v", err)
	}
}

func TestHealthUnhealthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"loading"}`))
	}))
	defer srv.Close()

	if err := New(srv.URL).Health(context.Background()); err == nil {
		t.Fatal("Health: ожидалась ошибка для состояния loading")
	}
}

func TestBadURL(t *testing.T) {
	if err := New("").Health(context.Background()); !errors.Is(err, ErrBadURL) {
		t.Fatalf("ожидалась ErrBadURL, получено %v", err)
	}
	if _, err := New("ftp://silero").Voices(context.Background()); !errors.Is(err, ErrBadURL) {
		t.Fatalf("ожидалась ErrBadURL, получено %v", err)
	}
}

// fakeSilero поднимает сервер с тем же контрактом, что у silero-tts-service:
// / (состояние), /voices (список строками), /settings (JSON), /process (WAV).
func fakeSilero(t *testing.T, wav []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`{"status":"work"}`))
		case "/voices":
			_, _ = w.Write([]byte("aidar\nbaya\nkseniya\nxenia\neugene\n"))
		case "/settings":
			_, _ = w.Write([]byte(`{"language":"ru","sample_rate":48000,"number_of_threads":12}`))
		case "/process":
			if r.Method != http.MethodPost {
				http.NotFound(w, r)
				return
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.PostFormValue("voice") == "" || r.PostFormValue("text") == "" {
				http.Error(w, "Parameters VOICE and INPUT_TEXT are required", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestVoices(t *testing.T) {
	srv := fakeSilero(t, makeWAV(48000, 1))

	voices, err := New(srv.URL).Voices(context.Background())
	if err != nil {
		t.Fatalf("Voices: %v", err)
	}
	if len(voices) != 5 {
		t.Fatalf("голосов %d, ожидалось 5", len(voices))
	}
	if voices[0].ID != "aidar" || voices[4].ID != "eugene" {
		t.Errorf("порядок голосов: %v", voices)
	}
	for _, v := range voices {
		if v.Language != "ru-RU" || v.SampleRate != 48000 {
			t.Errorf("поля голоса %+v, ожидались язык ru-RU и 48000 Гц", v)
		}
	}
}

func TestVoicesTolerantToBadSettings(t *testing.T) {
	// /settings недоступен: голоса всё равно возвращаются, поля пустые.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/voices" {
			_, _ = w.Write([]byte("[\"aidar\",\"baya\"]"))
			return
		}
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()

	voices, err := New(srv.URL).Voices(context.Background())
	if err != nil {
		t.Fatalf("Voices: %v", err)
	}
	if len(voices) != 2 || voices[0].ID != "aidar" {
		t.Fatalf("голоса: %+v", voices)
	}
	if voices[0].Language != "" || voices[0].SampleRate != 0 {
		t.Errorf("без /settings поля должны быть пустыми: %+v", voices[0])
	}
}

func TestInfo(t *testing.T) {
	srv := fakeSilero(t, makeWAV(48000, 1))

	info, err := New(srv.URL).Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.Name != "aidar" || info.Language != "ru-RU" || info.SampleRate != 48000 {
		t.Errorf("Info: %+v", info)
	}
}

func TestSynthesize(t *testing.T) {
	wav := makeWAV(48000, 2)
	var gotText, gotVoice, gotType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/process" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		gotType = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		gotText, gotVoice = r.PostFormValue("text"), r.PostFormValue("voice")
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wav)
	}))
	defer srv.Close()

	client := New(srv.URL)
	res, err := client.Synthesize(context.Background(), SynthRequest{Text: "Проверка озвучки", Voice: "baya"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if gotType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q", gotType)
	}
	if gotText != "Проверка озвучки" || gotVoice != "baya" {
		t.Errorf("запрос к серверу: text=%q voice=%q", gotText, gotVoice)
	}
	if res.SampleRate != 48000 || res.Channels != 1 || res.Bits != 16 {
		t.Errorf("параметры WAV: %+v", res)
	}
	if res.Duration != 2*time.Second {
		t.Errorf("длительность %v, ожидалось 2s", res.Duration)
	}
	if res.Elapsed <= 0 {
		t.Errorf("время синтеза не измерено")
	}
	if res.Ratio() <= 0 {
		t.Errorf("Ratio() = %v, ожидалось положительное", res.Ratio())
	}
}

// Пустой голос означает «первый голос сервера»: сервис Silero без голоса
// отвечает 400, поэтому клиент подставляет первый из списка.
func TestSynthesizeDefaultVoice(t *testing.T) {
	var gotVoice string
	wav := makeWAV(48000, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/voices":
			_, _ = w.Write([]byte("aidar\nbaya\n"))
		case "/process":
			_ = r.ParseForm()
			gotVoice = r.PostFormValue("voice")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if _, err := New(srv.URL).Synthesize(context.Background(), SynthRequest{Text: "тест"}); err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if gotVoice != "aidar" {
		t.Errorf("голос = %q, ожидался первый из списка aidar", gotVoice)
	}
}

// Сервер не знает голос (например, он остался от прежнего движка): клиент
// повторяет запрос с первым голосом сервера вместо ошибки «Invalid speaker».
func TestSynthesizeUnknownVoiceFallsBack(t *testing.T) {
	wav := makeWAV(48000, 1)
	var voices []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/voices":
			_, _ = w.Write([]byte("aidar\nbaya\n"))
		case "/process":
			_ = r.ParseForm()
			voice := r.PostFormValue("voice")
			voices = append(voices, voice)
			if voice != "aidar" && voice != "baya" {
				http.Error(w, "Invalid speaker: speaker "+voice+" not supported by this language", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := New(srv.URL).Synthesize(context.Background(), SynthRequest{Text: "тест", Voice: "ru_RU-dmitri-medium"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if len(res.Audio) == 0 {
		t.Fatal("пустой звук")
	}
	if len(voices) != 2 || voices[0] != "ru_RU-dmitri-medium" || voices[1] != "aidar" {
		t.Errorf("голоса запросов: %v, ожидались неизвестный и затем aidar", voices)
	}
}

// Ошибка 400 по другой причине не приводит ко второй попытке.
func TestSynthesizeBadRequestNoRetry(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/voices" {
			_, _ = w.Write([]byte("aidar\n"))
			return
		}
		calls++
		http.Error(w, "Parameters VOICE and INPUT_TEXT are required", http.StatusBadRequest)
	}))
	defer srv.Close()

	_, err := New(srv.URL).Synthesize(context.Background(), SynthRequest{Text: "тест", Voice: "aidar"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("ожидалась ошибка HTTP 400, получено %v", err)
	}
	if calls != 1 {
		t.Errorf("запросов к /process %d, ожидался один", calls)
	}
}

func TestSynthesizeEmptyAndLong(t *testing.T) {
	client := New("http://silero:5000")
	if _, err := client.Synthesize(context.Background(), SynthRequest{Text: "   "}); !errors.Is(err, ErrEmptyText) {
		t.Errorf("пустой текст: %v", err)
	}
	client.MaxText = 5
	if _, err := client.Synthesize(context.Background(), SynthRequest{Text: "123456"}); !errors.Is(err, ErrTooLong) {
		t.Errorf("длинный текст: %v", err)
	}
}

func TestSynthesizeErrors(t *testing.T) {
	t.Run("ошибка сервера", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "No text provided", http.StatusBadRequest)
		}))
		defer srv.Close()
		_, err := New(srv.URL).Synthesize(context.Background(), SynthRequest{Text: "тест"})
		if err == nil || !strings.Contains(err.Error(), "HTTP 400") {
			t.Fatalf("ожидалась ошибка HTTP 400, получено %v", err)
		}
	})
	t.Run("не WAV", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("<html>не аудио</html>"))
		}))
		defer srv.Close()
		_, err := New(srv.URL).Synthesize(context.Background(), SynthRequest{Text: "тест"})
		if !errors.Is(err, ErrBadAudio) {
			t.Fatalf("ожидалась ErrBadAudio, получено %v", err)
		}
	})
	t.Run("слишком большой ответ", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(makeWAV(22050, 2))
		}))
		defer srv.Close()
		client := New(srv.URL)
		client.MaxAudio = 100
		_, err := client.Synthesize(context.Background(), SynthRequest{Text: "тест"})
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("ожидалась ErrTooLarge, получено %v", err)
		}
	})
}

func TestParseWAVExtraChunk(t *testing.T) {
	// LIST-чанк перед data: парсер должен найти fmt и data, пропустив его.
	base := makeWAV(22050, 1)
	list := make([]byte, 8+10)
	copy(list[0:4], "LIST")
	binary.LittleEndian.PutUint32(list[4:8], 10)
	copy(list[8:], "INFO123456")
	joined := append([]byte{}, base[:36]...)
	joined = append(joined, list...)
	joined = append(joined, base[36:]...)
	// Размер RIFF не важен для разбора.
	joined[4] = byte(len(joined) - 8)

	info, err := ParseWAV(joined)
	if err != nil {
		t.Fatalf("ParseWAV: %v", err)
	}
	if info.SampleRate != 22050 || info.Duration != time.Second {
		t.Errorf("ParseWAV: %+v", info)
	}
}

func TestParseWAVBad(t *testing.T) {
	for _, data := range [][]byte{
		nil,
		[]byte("RIFF"),
		[]byte("RIFF\x00\x00\x00\x00WAVE"),
		[]byte("RIFX\x00\x00\x00\x00WAVEfmt "),
	} {
		if _, err := ParseWAV(data); !errors.Is(err, ErrBadAudio) {
			t.Errorf("ParseWAV(%q): ожидалась ErrBadAudio, получено %v", data, err)
		}
	}
}

// TestSileroLive проверяет клиент против настоящего сервера Silero.
// Запуск вручную:
//
//	EOPDS_SILERO_LIVE_URL=http://10.16.88.3:5000 go test -run TestSileroLive ./internal/media/silero -v
//
// Без переменной тест пропускается: в обычном прогоне внешний сервис не нужен.
func TestSileroLive(t *testing.T) {
	base := strings.TrimSpace(os.Getenv("EOPDS_SILERO_LIVE_URL"))
	if base == "" {
		t.Skip("EOPDS_SILERO_LIVE_URL не задан: проверка с настоящим Silero пропущена")
	}
	c := New(base)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := c.Health(ctx); err != nil {
		t.Fatalf("Health: %v", err)
	}
	voices, err := c.Voices(ctx)
	if err != nil || len(voices) == 0 {
		t.Fatalf("Voices: %v (%d голосов)", err, len(voices))
	}
	info, err := c.Info(ctx)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	res, err := c.Synthesize(ctx, SynthRequest{Text: "Проверка серверного голоса."})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if len(res.Audio) == 0 || res.Duration <= 0 || res.SampleRate == 0 {
		t.Fatalf("пустой результат: %d байт, %v, %d Гц", len(res.Audio), res.Duration, res.SampleRate)
	}
	t.Logf("голос %s (%s): синтез %v, речь %v, отношение %.2f, %d байт, %d Гц",
		info.Name, info.Language, res.Elapsed.Round(time.Millisecond),
		res.Duration.Round(time.Millisecond), res.Ratio(), len(res.Audio), res.SampleRate)
}
