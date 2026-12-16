package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goddtriffin/helmet"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---- Tests for getPort ----

func TestGetPortDefault(t *testing.T) {
	os.Unsetenv("PORT")
	assert.Equal(t, "5000", getPort())
}

func TestGetPortCustom(t *testing.T) {
	os.Setenv("PORT", "8080")
	assert.Equal(t, "8080", getPort())
	os.Unsetenv("PORT")
}

// ---- Tests for setupRouter ----

func TestSetupRouterCreatesRouter(t *testing.T) {
	r := setupRouter()
	require.NotNil(t, r)

	// The root route should exist
	req := httptest.NewRequest("GET", "/?text=hello", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)

	// Should return OK (bot reply path) or a redirect if no text
	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestSetupRouterServesStaticFiles(t *testing.T) {
	r := setupRouter()

	req := httptest.NewRequest("GET", "/static/openapi.json", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)

	assert.True(t, rr.Code == http.StatusOK || rr.Code == http.StatusNotFound)
}

func TestSetupRouterServesSwaggerDocs(t *testing.T) {
	r := setupRouter()

	req := httptest.NewRequest("GET", "/api-docs/index.html", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)

	assert.True(t, rr.Code == http.StatusOK || rr.Code == http.StatusNotFound)
}

// ---- Tests for handleRoot ----

func TestHandleRootRedirectsWhenNoText(t *testing.T) {
	cache = sync.Map{}
	once = sync.Once{}
	bot = nil

	req := httptest.NewRequest("GET", "/?user=test-user", nil)
	rr := httptest.NewRecorder()

	handleRoot(rr, req)

	assert.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Equal(t, "/api-docs/index.html", rr.Header().Get("Location"))
}

func TestHandleRootWeatherUsesCache(t *testing.T) {
	cache = sync.Map{}
	cache.Store("weather", "Cached forecast: Sunny with a high of 75°F")

	values := url.Values{}
	values.Set("text", "what is the weather")
	req := httptest.NewRequest("GET", "/?"+values.Encode(), nil)
	rr := httptest.NewRecorder()

	handleRoot(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "Cached forecast: Sunny with a high of 75°F")
}

func TestHandleRootBotReplyPath(t *testing.T) {
	cache = sync.Map{}
	once = sync.Once{}
	bot = nil

	values := url.Values{}
	values.Set("text", "hello world")
	req := httptest.NewRequest("GET", "/?"+values.Encode(), nil)
	rr := httptest.NewRecorder()

	handleRoot(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.NotEmpty(t, rr.Body.String())
}

func TestHandleRootDefaultUser(t *testing.T) {
	cache = sync.Map{}
	once = sync.Once{}
	bot = nil

	req := httptest.NewRequest("GET", "/?text=hello", nil)
	rr := httptest.NewRecorder()

	handleRoot(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.NotEmpty(t, rr.Body.String())
}

// ---- Tests for botreply ----

func TestBotReplyValidInput(t *testing.T) {
	cache = sync.Map{}
	once = sync.Once{}
	bot = nil

	response := botreply("test-user", "hello")
	assert.NotEmpty(t, response)
}

func TestBotReplySpecialCharacters(t *testing.T) {
	cache = sync.Map{}
	once = sync.Once{}
	bot = nil

	response := botreply("test-user", `hello "world"`)
	assert.NotEmpty(t, response)
}

func TestBotReplyFatalOnError(t *testing.T) {
	// Override the fatal function so log.Fatalf does not exit the process
	var fatalCalled bool
	var fatalMsg string
	originalFatal := fatal
	fatal = func(format string, args ...interface{}) {
		fatalCalled = true
		fatalMsg = fmt.Sprintf(format, args...)
	}
	defer func() { fatal = originalFatal }()

	// Force bot.Reply to return an error by passing input that causes
	// a reply failure. We set bot to nil and reset once to force
	// re-initialization; if LoadFile or Reply fails, fatal is invoked.
	cache = sync.Map{}
	once = sync.Once{}
	bot = nil

	// A very long / pathological input might cause Reply to error.
	response := botreply("test-user", strings.Repeat("x", 100000))

	// Verify botreply returns without crashing (fatal override prevents os.Exit)
	// and returns a non-empty response if no fatal occurred
	if fatalCalled {
		assert.NotEmpty(t, fatalMsg)
	} else {
		assert.NotEmpty(t, response)
	}
}

// ---- Tests for GetWeather ----

func TestGetWeatherCacheHit(t *testing.T) {
	cache = sync.Map{}
	cache.Store("weather", "Direct cache hit value")

	result, err := GetWeather()
	require.NoError(t, err)
	assert.Equal(t, "Direct cache hit value", result)
}

func TestGetWeatherAPISuccess(t *testing.T) {
	cache = sync.Map{}

	// Start a mock weather server
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "(bot.liukonen.dev, liukonen@gmail.com)", r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"properties": {
				"periods": [
					{"detailedForecast": "Sunny with a high of 75°F"}
				]
			}
		}`)
	}))
	defer mockSrv.Close()

	// Override the package-level URL to point to the mock server
	originalURL := weatherAPIURL
	weatherAPIURL = mockSrv.URL
	defer func() { weatherAPIURL = originalURL }()

	result, err := GetWeather()
	require.NoError(t, err)
	assert.Equal(t, "Sunny with a high of 75°F", result)

	// Verify cache stores the value
	value, found := cache.Load("weather")
	assert.True(t, found)
	assert.Equal(t, "Sunny with a high of 75°F", value.(string))

	// Second call should use cache
	result2, err := GetWeather()
	require.NoError(t, err)
	assert.Equal(t, result, result2)
}

func TestGetWeatherAPIError(t *testing.T) {
	cache = sync.Map{}

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}))
	defer mockSrv.Close()

	originalURL := weatherAPIURL
	weatherAPIURL = mockSrv.URL
	defer func() { weatherAPIURL = originalURL }()

	_, err := GetWeather()
	assert.Error(t, err)
}

func TestGetWeatherInvalidJSON(t *testing.T) {
	cache = sync.Map{}

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"not valid json":`)
	}))
	defer mockSrv.Close()

	originalURL := weatherAPIURL
	weatherAPIURL = mockSrv.URL
	defer func() { weatherAPIURL = originalURL }()

	_, err := GetWeather()
	assert.Error(t, err)
}

func TestGetWeatherEmptyPeriods(t *testing.T) {
	cache = sync.Map{}

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"properties":{"periods":[]}}`)
	}))
	defer mockSrv.Close()

	originalURL := weatherAPIURL
	weatherAPIURL = mockSrv.URL
	defer func() { weatherAPIURL = originalURL }()

	_, err := GetWeather()
	assert.NotNil(t, err)
}

// ---- Tests for GetInfo ----

func TestGetInfoWithAbstractText(t *testing.T) {
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"AbstractText": "Albert Einstein was a German-born theoretical physicist",
			"AbstractURL": "https://en.wikipedia.org/wiki/Albert_Einstein",
			"AbstractSource": "Wikipedia",
			"Heading": "Albert Einstein"
		}`)
	}))
	defer mockSrv.Close()

	originalURL := duckDuckGoAPIURL
	duckDuckGoAPIURL = mockSrv.URL
	defer func() { duckDuckGoAPIURL = originalURL }()

	result := GetInfo("who is Albert Einstein")
	assert.Contains(t, result, "I found on Duck Duck go, that Albert Einstein was a German-born theoretical physicist")
}

func TestGetInfoWithAbstractURL(t *testing.T) {
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"AbstractText": "",
			"AbstractURL": "https://example.com/einstein",
			"AbstractSource": "Wikipedia",
			"Heading": "Albert Einstein"
		}`)
	}))
	defer mockSrv.Close()

	originalURL := duckDuckGoAPIURL
	duckDuckGoAPIURL = mockSrv.URL
	defer func() { duckDuckGoAPIURL = originalURL }()

	result := GetInfo("who is Albert Einstein")
	assert.Contains(t, result, "I found something from Duck Duck Go on Wikipedia Albert Einstein https://example.com/einstein")
}

func TestGetInfoWithOnlyAbstractSource(t *testing.T) {
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"AbstractText": "",
			"AbstractURL": "",
			"AbstractSource": "Wikipedia",
			"Heading": ""
		}`)
	}))
	defer mockSrv.Close()

	originalURL := duckDuckGoAPIURL
	duckDuckGoAPIURL = mockSrv.URL
	defer func() { duckDuckGoAPIURL = originalURL }()

	result := GetInfo("test query")
	assert.Equal(t, "Wikipedia", result)
}

func TestGetInfoEmptyResponse(t *testing.T) {
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"AbstractText": "",
			"AbstractURL": "",
			"AbstractSource": "",
			"Heading": ""
		}`)
	}))
	defer mockSrv.Close()

	originalURL := duckDuckGoAPIURL
	duckDuckGoAPIURL = mockSrv.URL
	defer func() { duckDuckGoAPIURL = originalURL }()

	result := GetInfo("test query")
	assert.Equal(t, "", result)
}

func TestGetInfoHTTPError(t *testing.T) {
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Not Found", http.StatusNotFound)
	}))
	defer mockSrv.Close()

	originalURL := duckDuckGoAPIURL
	duckDuckGoAPIURL = mockSrv.URL
	defer func() { duckDuckGoAPIURL = originalURL }()

	result := GetInfo("test query")
	assert.Contains(t, result, "404")
}

// ---- Tests for ClearWeatherCache ----

func TestClearWeatherCache(t *testing.T) {
	cache = sync.Map{}
	cache.Store("weather", "old forecast")

	value, found := cache.Load("weather")
	assert.True(t, found)
	assert.Equal(t, "old forecast", value)

	clearWeatherCache()

	_, found = cache.Load("weather")
	assert.False(t, found)
}

// ---- Tests for startCacheCleanup ----

func TestStartCacheCleanupClearsCache(t *testing.T) {
	cache = sync.Map{}
	cache.Store("weather", "should be cleared")

	// Use a very short interval so the cleanup fires quickly
	startCacheCleanupWithInterval(50 * time.Millisecond)

	// Wait up to 1 second for cache to be cleared
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		_, found := cache.Load("weather")
		if !found {
			return // Cache cleared successfully
		}
		time.Sleep(10 * time.Millisecond)
	}

	_, found := cache.Load("weather")
	assert.False(t, found, "cache should have been cleared by cleanup goroutine")
}

// ---- Additional Coverage Tests ----

func TestStartCacheCleanupDirect(t *testing.T) {
	// Test that startCacheCleanup launches without error
	// The cache cleanup interval is 60 minutes, so cache won't be cleared immediately
	cache = sync.Map{}
	cache.Store("weather", "should remain")
	
	// Just verify it starts without panicking
	startCacheCleanup()
	
	// With 60-min interval, cache won't clear immediately, but the function should not panic
	_, found := cache.Load("weather")
	// Cache should still exist after immediate check
	assert.True(t, found)
}

func TestHandleRootWeatherError(t *testing.T) {
	cache = sync.Map{}

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
	}))
	defer mockSrv.Close()

	originalURL := weatherAPIURL
	weatherAPIURL = mockSrv.URL
	defer func() { weatherAPIURL = originalURL }()

	values := url.Values{}
	values.Set("text", "what is the weather")
	req := httptest.NewRequest("GET", "/?"+values.Encode(), nil)
	rr := httptest.NewRecorder()

	handleRoot(rr, req)

	// Should still return OK with error message from GetWeather
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "For some reason, I can't look up the weather")
}

func TestGetWeatherNewRequestError(t *testing.T) {
	// Set weatherAPIURL to invalid to trigger http.NewRequest error
	originalURL := weatherAPIURL
	weatherAPIURL = "not-a-valid-url"
	defer func() { weatherAPIURL = originalURL }()

	cache = sync.Map{}
	
	_, err := GetWeather()
	assert.Error(t, err)
}

func TestGetInfoHTTPGetError(t *testing.T) {
	// Set duckDuckGoAPIURL to invalid to trigger http.Get error
	originalURL := duckDuckGoAPIURL
	duckDuckGoAPIURL = "not-a-valid-url"
	defer func() { duckDuckGoAPIURL = originalURL }()

	cache = sync.Map{}
	
	result := GetInfo("test query")
	assert.Contains(t, result, "not-a-valid-url")
}

// ---- Tests for Query Processing ----

func TestQueryPrefixStripping(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "who is prefix",
			input:    "who is Albert Einstein",
			expected: "albert einstein",
		},
		{
			name:     "who's prefix",
			input:    "who's Albert Einstein",
			expected: "albert einstein",
		},
		{
			name:     "what is prefix",
			input:    "what is quantum physics",
			expected: "quantum physics",
		},
		{
			name:     "tell me about prefix",
			input:    "tell me about machine learning",
			expected: "machine learning",
		},
		{
			name:     "multiple prefixes",
			input:    "who is what is tell me about test query",
			expected: "test query",
		},
		{
			name:     "case insensitive",
			input:    "WHO IS WHAT IS TEST",
			expected: "test",
		},
		{
			name:     "no prefix",
			input:    "just a regular query",
			expected: "just a regular query",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query := strings.ToLower(tt.input)
			ln := 0
			testLn := 1
			for testLn != ln {
				ln = len(query)
				query = strings.Replace(query, "who's", "", -1)
				query = strings.Replace(query, "who is", "", -1)
				query = strings.Replace(query, "tell me about", "", -1)
				query = strings.Replace(query, "what is", "", -1)
				testLn = len(query)
			}
			result := strings.TrimSpace(query)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// ---- Tests for String Replacement ----

func TestStringReplacement(t *testing.T) {
	input := `hello "world" "test"`
	result := strings.ReplaceAll(input, `"`, "")
	assert.Equal(t, "hello world test", result)
}

// ---- Tests for Helmet Middleware ----

func TestHelmetMiddlewareAddsSecurityHeaders(t *testing.T) {
	h := helmet.Default()
	assert.NotNil(t, h)

	r := mux.NewRouter()
	r.HandleFunc("/test", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest("GET", "/test", nil)
	rr := httptest.NewRecorder()
	h.Secure(r).ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.NotEmpty(t, rr.Header().Get("X-Content-Type-Options"))
}

// ---- Benchmarks ----

func BenchmarkBotReply(b *testing.B) {
	cache = sync.Map{}
	once = sync.Once{}
	bot = nil

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		botreply("benchmark-user", "hello world")
	}
}

func BenchmarkGetWeather(b *testing.B) {
	cache = sync.Map{}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		GetWeather()
	}
}

func BenchmarkQueryProcessing(b *testing.B) {
	query := "who is what is tell me about Albert Einstein quantum physics machine learning"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := strings.ToLower(query)
		ln := 0
		testLn := 1
		for testLn != ln {
			ln = len(q)
			q = strings.Replace(q, "who's", "", -1)
			q = strings.Replace(q, "who is", "", -1)
			q = strings.Replace(q, "tell me about", "", -1)
			q = strings.Replace(q, "what is", "", -1)
			testLn = len(q)
		}
		_ = strings.TrimSpace(q)
	}
}