package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aichaos/rivescript-go"
	"github.com/goddtriffin/helmet"
	"github.com/gorilla/mux"
	"github.com/swaggo/http-swagger"
)

var (
	cache = sync.Map{}
	bot   *rivescript.RiveScript
	once  sync.Once
)

// Package-level URLs to allow tests to override them
var (
	weatherAPIURL   = "https://api.weather.gov/gridpoints/MKX/80,70/forecast"
	duckDuckGoAPIURL = "https://api.duckduckgo.com/"
)

// Package-level fatal function for testability
var fatal = log.Fatalf

func main() {
	go startCacheCleanup()

	r := setupRouter()

	port := getPort()

	h := helmet.Default()
	fmt.Println("GO Gorilla mux is working on port", port)
	log.Fatal(http.ListenAndServe(":"+port, h.Secure(r)))
}

// startCacheCleanup launches a background goroutine that periodically
// clears the cached weather data.
func startCacheCleanup() {
	startCacheCleanupWithInterval(60 * time.Minute)
}

// startCacheCleanupWithInterval runs the cache cleanup loop with a custom
// interval. Exposed for testing purposes.
func startCacheCleanupWithInterval(interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		for range ticker.C {
			clearWeatherCache()
		}
	}()
}

// clearWeatherCache clears the weather cache entry. Exposed for testing.
func clearWeatherCache() {
	cache.Delete("weather")
}

// setupRouter builds and returns the mux router with all routes.
func setupRouter() *mux.Router {
	r := mux.NewRouter()

	r.HandleFunc("/", handleRoot)

	r.PathPrefix("/static/").Handler(http.StripPrefix("/static/", http.FileServer(http.Dir("./static/"))))

	r.PathPrefix("/api-docs/").Handler(
		httpSwagger.Handler(
			httpSwagger.URL("../static/openapi.json"),
			httpSwagger.DeepLinking(true),
			httpSwagger.DocExpansion("none"),
		),
	).Methods(http.MethodGet)

	return r
}

// getPort returns the port to listen on, from the PORT env var or default.
func getPort() string {
	if p := os.Getenv("PORT"); p != "" {
		return p
	}
	return "5000"
}

// handleRoot is the request handler for the root route.
func handleRoot(w http.ResponseWriter, r *http.Request) {
	user := r.URL.Query().Get("user")
	if user == "" {
		user = "local-user"
	}

	rawInput := r.URL.Query().Get("text")
	if rawInput == "" {
		http.Redirect(w, r, "/api-docs/index.html", http.StatusSeeOther)
		return
	}

	query := strings.ToLower(rawInput)
	if strings.Contains(query, "weather") {
		output, err := GetWeather()
		if err != nil {
			fmt.Fprintf(w, "For some reason, I can't look up the weather... odd. I'm indoors, so it doesn't matter to me anyway.")
			return
		}
		fmt.Fprint(w, output)
	} else if strings.Contains(query, "who's") || strings.Contains(query, "who is") || strings.Contains(query, "tell me about") || strings.Contains(query, "what is") {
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
		fmt.Fprint(w, GetInfo(rawInput))
	} else {
		rawInput = strings.ReplaceAll(rawInput, `"`, "")
		fmt.Fprint(w, botreply(user, rawInput))
	}
}

func botreply(user string, input string) string {
	once.Do(func() {
		bot = rivescript.New(rivescript.WithUTF8())
		bot.LoadFile("rs-standard.rive")
		bot.SortReplies()
	})
	response, err := bot.Reply(user, input)
	if err != nil {
		fatal("Error loading file: %s\n", err)
	}
	return response
}

type weatherData struct {
	Properties struct {
		Periods []struct {
			DetailedForecast string `json:"detailedForecast"`
		} `json:"periods"`
	} `json:"properties"`
}

// GetWeather fetches the current weather forecast, with in-memory caching.
func GetWeather() (string, error) {
	value, found := cache.Load("weather")

	if found {
		return value.(string), nil
	} else {
		req, err := http.NewRequest("GET", weatherAPIURL, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "(bot.liukonen.dev, liukonen@gmail.com)")
		client := &http.Client{}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", err
		}

		var data weatherData
		err = json.Unmarshal(body, &data)
		if err != nil {
			return "", err
		}
		if len(data.Properties.Periods) == 0 {
			return "", fmt.Errorf("no forecast periods in response")
		}
		responseValue := data.Properties.Periods[0].DetailedForecast
		cache.Store("weather", responseValue)
		return responseValue, nil
	}
}

// GetInfo queries the DuckDuckGo instant answer API for the given query.
func GetInfo(request string) string {
	apiURL := duckDuckGoAPIURL
	params := url.Values{}
	params.Add("q", request)
	params.Add("format", "json")

	res, err := http.Get(apiURL + "?" + params.Encode())
	if err != nil {
		return err.Error()
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return fmt.Sprintf("HTTP %d", res.StatusCode)
	}

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return err.Error()
	}

	var result map[string]interface{}
	err = json.Unmarshal(body, &result)
	if err != nil {
		return err.Error()
	}

	abstractText, ok := result["AbstractText"].(string)
	if ok && abstractText != "" {
		return fmt.Sprintf("I found on Duck Duck go, that %s", abstractText)
	}

	abstractURL, ok := result["AbstractURL"].(string)
	if ok && abstractURL != "" {
		abstractSource, _ := result["AbstractSource"].(string)
		heading, _ := result["Heading"].(string)
		return fmt.Sprintf("I found something from Duck Duck Go on %s %s %s", abstractSource, heading, abstractURL)
	}

	abstractSource, _ := result["AbstractSource"].(string)
	return abstractSource
}
