package piper

import (
	"context"
	"encoding/binary"
	"encoding/json"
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
		{"http://piper:5000", "http://piper:5000", false},
		{"  http://piper:5000/  ", "http://piper:5000", false},
		{"https://speech.example.com/api/", "https://speech.example.com/api", false},
		{"", "", false},
		{"piper:5000", "", true},
		{"ftp://piper", "", true},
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
		if r.URL.Path != "/health" {
			t.Errorf("путь /health, получен %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"status":"healthy"}`))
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
	if _, err := New("ftp://piper").Voices(context.Background()); !errors.Is(err, ErrBadURL) {
		t.Fatalf("ожидалась ErrBadURL, получено %v", err)
	}
}

func TestVoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/voices" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{
			"ru_RU-irina-medium": {"audio": {"sample_rate": 22050, "quality": "medium"}, "num_speakers": 1, "language": {"code": "ru_RU"}},
			"ru_RU-dmitri-medium": {"audio": {"sample_rate": 22050}, "num_speakers": 1, "language": {"code": "ru_RU"}},
			"en_US-lessac-medium": {"audio": {"sample_rate": 22050}, "num_speakers": 1}
		}`))
	}))
	defer srv.Close()

	voices, err := New(srv.URL).Voices(context.Background())
	if err != nil {
		t.Fatalf("Voices: %v", err)
	}
	if len(voices) != 3 {
		t.Fatalf("голосов %d, ожидалось 3", len(voices))
	}
	// Сортировка по id: en_US первым.
	if voices[0].ID != "en_US-lessac-medium" {
		t.Errorf("первый голос %q, ожидался en_US-lessac-medium", voices[0].ID)
	}
	var irina Voice
	for _, v := range voices {
		if v.ID == "ru_RU-irina-medium" {
			irina = v
		}
	}
	if irina.SampleRate != 22050 || irina.Language != "ru_RU" || irina.NumSpeakers != 1 || irina.Quality != "medium" {
		t.Errorf("разбор конфига голоса: %+v", irina)
	}
}

func TestInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"voice":{"name":"ru_RU-irina-medium","language":"ru","num_speakers":1,"speakers":[{"id":0,"name":"Irina"}],"defaults":{"speaker_id":0,"length_scale":1.0}},"last":null}`))
	}))
	defer srv.Close()

	info, err := New(srv.URL).Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.Name != "ru_RU-irina-medium" || info.Language != "ru" || info.LengthScale != 1.0 {
		t.Errorf("Info: %+v", info)
	}
}

func TestSynthesize(t *testing.T) {
	wav := makeWAV(22050, 2)
	var gotReq map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/synthesize" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotReq)
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wav)
	}))
	defer srv.Close()

	client := New(srv.URL)
	res, err := client.Synthesize(context.Background(), SynthRequest{
		Text: "Проверка озвучки", Voice: "ru_RU-irina-medium", LengthScale: 1.2,
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if gotReq["text"] != "Проверка озвучки" || gotReq["voice"] != "ru_RU-irina-medium" {
		t.Errorf("запрос к серверу: %v", gotReq)
	}
	if gotReq["length_scale"] != 1.2 {
		t.Errorf("length_scale = %v, ожидалось 1.2", gotReq["length_scale"])
	}
	if res.SampleRate != 22050 || res.Channels != 1 || res.Bits != 16 {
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

func TestSynthesizeEmptyAndLong(t *testing.T) {
	client := New("http://piper:5000")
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

// TestPiperLive проверяет клиент против настоящего сервера Piper.
// Запуск вручную:
//
//	EOPDS_PIPER_LIVE_URL=http://127.0.0.1:5000 go test -run TestPiperLive ./internal/media/piper -v
//
// Без переменной тест пропускается: в обычном прогоне внешний сервис не нужен.
func TestPiperLive(t *testing.T) {
	base := strings.TrimSpace(os.Getenv("EOPDS_PIPER_LIVE_URL"))
	if base == "" {
		t.Skip("EOPDS_PIPER_LIVE_URL не задан: проверка с настоящим Piper пропущена")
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
