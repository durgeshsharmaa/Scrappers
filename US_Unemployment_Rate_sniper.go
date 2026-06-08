package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ═══════════════════════════════════════════════════════════════
// 📅 EVENT CONFIGURATION
// ═══════════════════════════════════════════════════════════════
// Event: US Unemployment Rate
// Time: Feb 11, 2026 at 13:30:00 UTC (19:00 IST)
const (
	EventName    = "US Unemployment Rate"
	EventTimeUTC = "2026-02-11 13:30:00"
)

// ═══════════════════════════════════════════════════════════════
// ⚙️ CONFIGURATION & STRUCTS
// ═══════════════════════════════════════════════════════════════

type Result struct {
	Source    string
	Period    string
	Value     string
	Timestamp time.Time
	ETag      string
	LastMod   string
}

type Scraper interface {
	Name() string
	URL() string
	FetchWithHeaders(client *http.Client) (*Result, error)
}

// Global baseline for hybrid detection
var baselineData = struct {
	sync.RWMutex
	data map[string]struct {
		ETag    string
		LastMod string
		Period  string
		Value   string
	}
}{
	data: make(map[string]struct {
		ETag    string
		LastMod string
		Period  string
		Value   string
	}),
}

// ═══════════════════════════════════════════════════════════════
// 🕵️ SOURCES
// ═══════════════════════════════════════════════════════════════

// --- Source 1: BLS News Release (HTML Regex) ---
type BLSNewsScraper struct{}

func (s *BLSNewsScraper) Name() string { return "BLS News Release" }
func (s *BLSNewsScraper) URL() string  { return "https://www.bls.gov/news.release/empsit.htm" }

func (s *BLSNewsScraper) FetchWithHeaders(client *http.Client) (*Result, error) {
	req, err := http.NewRequest("GET", s.URL(), nil)
	if err != nil {
		return nil, err
	}
	// Mimic browser
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.5")
	req.Header.Set("Connection", "keep-alive")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	body := string(bodyBytes)

	// Regex for Unemployment Rate
	// look for "unemployment rate" ... "percent"
	// Example: "The unemployment rate was unchanged at 3.7 percent in January"
	reValue := regexp.MustCompile(`(?i)unemployment rate.*?(\d+\.\d+)\s+percent`)
	matches := reValue.FindStringSubmatch(body)

	value := "N/A"
	if len(matches) > 1 {
		value = matches[1] + "%"
	}

	// Regex for Period
	// Strategy 1: "THE EMPLOYMENT SITUATION -- JANUARY 2026"
	rePeriod := regexp.MustCompile(`(?i)EMPLOYMENT SITUATION\s*[-–—]\s*(\w+\s+\d{4})`)
	matchPeriod := rePeriod.FindStringSubmatch(body)
	period := "Unknown"

	if len(matchPeriod) > 1 {
		period = strings.Title(strings.ToLower(matchPeriod[1]))
	} else {
		// Strategy 2: Look for Month in the first paragraph "changed little in December"
		// This is risky but often works if the header is weird
		reMonth := regexp.MustCompile(`(?i)unemployment rate.*?in\s+([A-Z][a-z]+)`)
		matchMonth := reMonth.FindStringSubmatch(body)
		if len(matchMonth) > 1 {
			period = matchMonth[1] + " (Context)"
		} else {
			reLittle := regexp.MustCompile(`(?i)changed little in\s+([A-Z][a-z]+)`)
			matchLittle := reLittle.FindStringSubmatch(body)
			if len(matchLittle) > 1 {
				period = matchLittle[1] + " (Context)"
			}
		}
	}

	return &Result{
		Source:    s.Name(),
		Period:    period,
		Value:     value,
		Timestamp: time.Now().UTC(),
		ETag:      resp.Header.Get("ETag"),
		LastMod:   resp.Header.Get("Last-Modified"),
	}, nil
}

// --- Source 2: BLS Table A-1 (HTML Regex/Row) ---
type BLSTableA1Scraper struct{}

func (s *BLSTableA1Scraper) Name() string { return "BLS Table A-1" }
func (s *BLSTableA1Scraper) URL() string  { return "https://www.bls.gov/news.release/empsit.t01.htm" }

func (s *BLSTableA1Scraper) FetchWithHeaders(client *http.Client) (*Result, error) {
	req, err := http.NewRequest("GET", s.URL(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36")
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	body := string(bodyBytes)

	// 1. Extract Headers (Dates) from thead
	// Structure: <thead>...<tr>...<th>Dec.<br />2024</th>...</tr>...</thead>
	var period = "Unknown"
	reHeaderRow := regexp.MustCompile(`(?is)<thead>.*?<tr.*?>.*?<tr.*?>(.*?)</tr>.*?</thead>`)
	headerRowMatch := reHeaderRow.FindStringSubmatch(body)

	if len(headerRowMatch) > 1 {
		// Find individual <th> content
		reTh := regexp.MustCompile(`(?is)<th.*?>(.*?)</th>`)
		thMatches := reTh.FindAllStringSubmatch(headerRowMatch[1], -1)
		if len(thMatches) > 0 {
			lastTh := thMatches[len(thMatches)-1][1]
			// Clean: "Dec.<br />2025" -> "Dec. 2025"
			clean := regexp.MustCompile(`<.*?>`).ReplaceAllString(lastTh, " ")
			clean = strings.ReplaceAll(clean, "&nbsp;", " ")
			period = strings.Join(strings.Fields(clean), " ")
		}
	} else {
		// Fallback to old date strategy
		reDate := regexp.MustCompile(`(?i)(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\.?\s*20\d{2}`)
		dateMatches := reDate.FindAllString(body, -1)
		if len(dateMatches) > 0 {
			period = dateMatches[len(dateMatches)-1]
		}
	}

	// 2. Find "Unemployment rate" row
	// Target the specific table row structure
	reRow := regexp.MustCompile(`(?is)(>Unemployment rate<.*?(</tr>|</table>))`)
	rowMatch := reRow.FindString(body)

	if rowMatch == "" {
		// Fallback
		reRow2 := regexp.MustCompile(`(?is)(Unemployment rate</p>.*?(</tr>|</table>))`)
		rowMatch = reRow2.FindString(body)
	}

	value := "N/A"
	if rowMatch != "" {
		// Find all <td>...</td>
		reTd := regexp.MustCompile(`(?is)<td.*?>(.*?)</td>`)
		tdMatches := reTd.FindAllStringSubmatch(rowMatch, -1)

		if len(tdMatches) > 0 {
			// Take the LAST column, which corresponds to the latest date
			lastTd := tdMatches[len(tdMatches)-1][1]

			// Extract number
			reNum := regexp.MustCompile(`(\d+\.\d+)`)
			numMatch := reNum.FindString(lastTd)
			if numMatch != "" {
				value = numMatch + "%"
			} else if strings.Contains(lastTd, "-") {
				// If explicit "-", it's pending/NA
				value = "N/A (Pending)"
			}
		}
	}

	return &Result{
		Source:    s.Name(),
		Period:    period,
		Value:     value,
		Timestamp: time.Now().UTC(),
		ETag:      resp.Header.Get("ETag"),
		LastMod:   resp.Header.Get("Last-Modified"),
	}, nil
}

// --- Source 3: BLS Public API v2 (JSON) ---
type BLSAPIScraper struct{}

func (s *BLSAPIScraper) Name() string { return "BLS Public API v2" }
func (s *BLSAPIScraper) URL() string  { return "https://api.bls.gov/publicAPI/v2/timeseries/data/" }

// API Structs
type BLSRequest struct {
	SeriesID  []string `json:"seriesid"`
	StartYear string   `json:"startyear"`
	EndYear   string   `json:"endyear"`
}

type BLSResponse struct {
	Status  string `json:"status"`
	Results struct {
		Series []struct {
			SeriesID string `json:"seriesID"`
			Data     []struct {
				Year       string `json:"year"`
				Period     string `json:"period"`     // e.g., "M12"
				PeriodName string `json:"periodName"` // e.g., "December"
				Value      string `json:"value"`
			} `json:"data"`
		} `json:"series"`
	} `json:"results"`
}

func (s *BLSAPIScraper) FetchWithHeaders(client *http.Client) (*Result, error) {
	// Current Year + Next Year (coverage)
	currentYear := time.Now().UTC().Year()
	startYear := fmt.Sprintf("%d", currentYear-1)
	endYear := fmt.Sprintf("%d", currentYear)

	payload := BLSRequest{
		SeriesID:  []string{"LNS14000000"}, // Unemployment Rate (Seasonally Adjusted)
		StartYear: startYear,
		EndYear:   endYear,
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest("POST", s.URL(), bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result BLSResponse
	if err := json.Unmarshal(bodyBytes, &result); err != nil {
		return nil, fmt.Errorf("JSON parse error: %v", err)
	}

	if result.Status != "REQUEST_SUCCEEDED" {
		return nil, fmt.Errorf("API Status: %s", result.Status)
	}

	period := "Unknown"
	value := "N/A"

	if len(result.Results.Series) > 0 && len(result.Results.Series[0].Data) > 0 {
		latest := result.Results.Series[0].Data[0]
		period = fmt.Sprintf("%s. %s", latest.PeriodName[:3], latest.Year) // "Dec. 2025"
		value = latest.Value + "%"
	}

	// ETag/LastMod might not be standard behavior for this POST API, but we capture if present
	return &Result{
		Source:    s.Name(),
		Period:    period,
		Value:     value,
		Timestamp: time.Now().UTC(),
		ETag:      resp.Header.Get("ETag"),
		LastMod:   resp.Header.Get("Last-Modified"),
	}, nil
}

// --- Source 4: BLS Latest CPS Data File (TXT) ---
type BLSFlatFileScraper struct{}

func (s *BLSFlatFileScraper) Name() string { return "BLS CPS Flat File" }
func (s *BLSFlatFileScraper) URL() string {
	return "https://download.bls.gov/pub/time.series/ln/ln.data.1.AllData"
}

func (s *BLSFlatFileScraper) FetchWithHeaders(client *http.Client) (*Result, error) {
	req, err := http.NewRequest("GET", s.URL(), nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Stream parse the large file
	scanner := bufio.NewScanner(resp.Body)
	// Increase buffer to handle potentially long lines, though typical lines are short
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	targetSeries := "LNS14000000"
	var lastMonthlyMatch string

	for scanner.Scan() {
		line := scanner.Text()
		// Optimization: check prefix first
		if len(line) > 15 && strings.HasPrefix(strings.TrimSpace(line), targetSeries) {
			fields := strings.Fields(line)
			// Fields: [0]SeriesID [1]Year [2]Period [3]Value ...
			if len(fields) >= 4 {
				period := fields[2]
				// We only want Monthly data (M01-M12), excluding Quarterly/Annual placeholders
				if strings.HasPrefix(period, "M") {
					lastMonthlyMatch = line
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scanner error: %v", err)
	}

	period := "Unknown"
	value := "N/A"

	if lastMonthlyMatch != "" {
		fields := strings.Fields(lastMonthlyMatch)
		// Re-extract safely
		if len(fields) >= 4 {
			year := fields[1]
			per := fields[2] // M12
			val := fields[3]

			// Convert M12 -> Dec
			monthMap := map[string]string{
				"M01": "Jan", "M02": "Feb", "M03": "Mar", "M04": "Apr",
				"M05": "May", "M06": "Jun", "M07": "Jul", "M08": "Aug",
				"M09": "Sep", "M10": "Oct", "M11": "Nov", "M12": "Dec",
			}
			if mName, ok := monthMap[per]; ok {
				period = fmt.Sprintf("%s. %s", mName, year)
			} else {
				period = fmt.Sprintf("%s %s", per, year)
			}

			value = val + "%"
		}
	}

	return &Result{
		Source:    s.Name(),
		Period:    period,
		Value:     value,
		Timestamp: time.Now().UTC(),
		ETag:      resp.Header.Get("ETag"),
		LastMod:   resp.Header.Get("Last-Modified"),
	}, nil
}

// ═══════════════════════════════════════════════════════════════

func main() {
	// Setup Console
	fmt.Println("═══════════════════════════════════════════════════════════════════════")
	fmt.Printf("🎯 %s Scraper - SNIPER MODE\n", EventName)
	fmt.Println("═══════════════════════════════════════════════════════════════════════")

	// Parse Event Time
	locUTC, _ := time.LoadLocation("UTC")
	eventTime, err := time.ParseInLocation("2006-01-02 15:04:05", EventTimeUTC, locUTC)
	if err != nil {
		fmt.Printf("❌ Error parsing event time: %v\n", err)
		return
	}

	// Display Times
	locIST, _ := time.LoadLocation("Asia/Kolkata") // Approximation
	if locIST == nil {
		locIST = time.FixedZone("IST", 5*3600+1800)
	}
	fmt.Printf("📅 Event Time (IST): %s\n", eventTime.In(locIST).Format("2006-01-02 15:04:05"))
	fmt.Printf("📅 Event Time (UTC): %s\n", eventTime.Format("2006-01-02 15:04:05"))
	fmt.Printf("🕐 Current Time (UTC): %s\n", time.Now().UTC().Format("2006-01-02 15:04:05"))
	fmt.Println("═══════════════════════════════════════════════════════════════════════")

	// Scrapers List
	scrapers := []Scraper{
		&BLSNewsScraper{},
		&BLSTableA1Scraper{},
		&BLSAPIScraper{},
		&BLSFlatFileScraper{},
	}

	client := &http.Client{Timeout: 5 * time.Second}

	// 1. Fetch Current Data
	fmt.Println("📊 Fetching Current Published Data...")
	fmt.Println("───────────────────────────────────────────────────────────────────────")

	var wg sync.WaitGroup
	resultsChan := make(chan *Result, len(scrapers))

	for _, s := range scrapers {
		wg.Add(1)
		go func(sc Scraper) {
			defer wg.Done()
			res, err := sc.FetchWithHeaders(client)
			if err != nil {
				fmt.Printf("❌ [%-20s] Error: %v\n", sc.Name(), err)
				return
			}
			// Initialize baseline
			baselineData.Lock()
			baselineData.data[sc.Name()] = struct{ ETag, LastMod, Period, Value string }{
				ETag:    res.ETag,
				LastMod: res.LastMod,
				Period:  res.Period,
				Value:   res.Value,
			}
			baselineData.Unlock()

			fmt.Printf("✅ [%-25s] Period: %-15s Value: %s\n", res.Source, res.Period, res.Value)
			resultsChan <- res
		}(s)
	}
	wg.Wait()
	close(resultsChan)
	fmt.Println("───────────────────────────────────────────────────────────────────────")
	fmt.Println("✅ Current data captured. Waiting for new release...")

	// 2. Countdown Loop
	testConnectionDone := false

	for {
		now := time.Now().UTC()
		remaining := eventTime.Sub(now)

		// A. Test Connections (1 min before)
		if remaining <= 1*time.Minute && remaining > 2*time.Second && !testConnectionDone {
			fmt.Printf("\n⏰ Countdown to Test Connection: 0s\n")
			fmt.Println("🔌 Testing connections (1 minute before event)...")
			fmt.Println("   Capturing baseline (headers + content) for hybrid detection...")

			// Update Baselines
			for _, s := range scrapers {
				// Serial for safety/logging clarity
				res, err := s.FetchWithHeaders(client)
				if err == nil {
					baselineData.Lock()
					baselineData.data[s.Name()] = struct{ ETag, LastMod, Period, Value string }{
						ETag:    res.ETag,
						LastMod: res.LastMod,
						Period:  res.Period,
						Value:   res.Value,
					}
					baselineData.Unlock()
					fmt.Printf("✅ [%s] Connected | Period: %s | ETag: %.10s...\n", s.Name(), res.Period, res.ETag)
				} else {
					fmt.Printf("❌ [%s] Failed: %v\n", s.Name(), err)
				}
			}
			testConnectionDone = true
			fmt.Printf("⏱  Final Countdown to Sniper Mode: %.0f seconds\n", remaining.Seconds())
		}

		// B. Sniper Mode Start (2 sec before)
		if remaining <= 2*time.Second {
			break
		}

		// C. Print Countdown
		if !testConnectionDone {
			if remaining > 1*time.Hour {
				fmt.Printf("\r⏱  Time remaining: %02dh %02dm %02ds   ", int(remaining.Hours()), int(remaining.Minutes())%60, int(remaining.Seconds())%60)
			} else {
				fmt.Printf("\r⏱  Time remaining: %02dm %02ds   ", int(remaining.Minutes())%60, int(remaining.Seconds())%60)
			}
		} else {
			fmt.Printf("\r🎯 Starting in: %.3f seconds   ", remaining.Seconds())
		}

		time.Sleep(100 * time.Millisecond)
	}

	// 3. SNIPER MODE
	fmt.Println("\n🎯 SNIPER MODE ACTIVATED!")
	fmt.Println("═══════════════════════════════════════════════════════════════════════")
	fmt.Println("   Using HYBRID detection: Headers (fast) + Content (reliable)")
	fmt.Println("═══════════════════════════════════════════════════════════════════════")

	finalResults := make([]*Result, 0)
	var finalLock sync.Mutex
	doneSources := make(map[string]bool)
	pollTicker := time.NewTicker(500 * time.Millisecond) // Headers check
	contentTicker := 0

	// Run for 3 minutes after event
	timeout := time.After(3 * time.Minute)

loop:
	for {
		select {
		case <-timeout:
			fmt.Println("\n⏰ Polling window complete (3 minutes elapsed)")
			break loop
		case <-pollTicker.C:
			contentTicker++
			checkContent := (contentTicker%5 == 0) // Every 5th tick (2.5s) check content

			var wgSniper sync.WaitGroup
			for _, s := range scrapers {
				if doneSources[s.Name()] {
					continue
				}

				wgSniper.Add(1)
				go func(sc Scraper) {
					defer wgSniper.Done()

					// Head Request first (Fast)
					req, _ := http.NewRequest("HEAD", sc.URL(), nil) // Head only
					// ... (Headers setup)
					resp, err := client.Do(req)
					if err != nil {
						return
					}
					resp.Body.Close()

					baselineData.RLock()
					base := baselineData.data[sc.Name()]
					baselineData.RUnlock()

					headerChanged := (resp.Header.Get("ETag") != "" && resp.Header.Get("ETag") != base.ETag) ||
						(resp.Header.Get("Last-Modified") != "" && resp.Header.Get("Last-Modified") != base.LastMod)

					// If headers changed OR it's time to check content fully
					if headerChanged || checkContent {
						// Full Fetch
						res, err := sc.FetchWithHeaders(client)
						if err != nil {
							return
						}

						// Detect Change
						contentChanged := (res.Period != base.Period) || (res.Value != base.Value)

						if contentChanged || headerChanged {
							method := "headers"
							if contentChanged && !headerChanged {
								method = "content"
							}
							if contentChanged && headerChanged {
								method = "headers+content"
							}

							// Double check it's actually NEW data (not just a glitch/revert)
							// Actually, if it differs from baseline, we assume update.
							// Logic: If Period is NEWER? Hard to parse safely.
							// Simple logic: If Value or Period differs from Baseline -> Log it

							finalLock.Lock()
							if !doneSources[sc.Name()] {
								doneSources[sc.Name()] = true
								res.Timestamp = time.Now().UTC()

								// Log
								fmt.Printf("[%s] 🚨 UPDATED! [%s] Period: %s | Value: %s (Detected by: %s)\n",
									res.Timestamp.Format("15:04:05.000"), sc.Name(), res.Period, res.Value, method)

								finalResults = append(finalResults, res)
							}
							finalLock.Unlock()
						}
					}
				}(s)
			}
			wgSniper.Wait()

			// Exit if all sources detected
			finalLock.Lock()
			if len(doneSources) == len(scrapers) {
				finalLock.Unlock()
				break loop
			}
			finalLock.Unlock()
		}
	}

	// 4. Final Performance Table
	fmt.Println("═══════════════════════════════════════════════════════════════════════")
	fmt.Println("📊 FINAL PERFORMANCE TABLE")
	fmt.Println("═══════════════════════════════════════════════════════════════════════")
	fmt.Println("RANK  SOURCE                    UPDATE TIME (UTC)    LATENCY         VALUE")
	fmt.Println("───────────────────────────────────────────────────────────────────────")

	// Sort by timestamp
	// ... (Simple bubble sort)
	for i := 0; i < len(finalResults); i++ {
		for j := i + 1; j < len(finalResults); j++ {
			if finalResults[i].Timestamp.After(finalResults[j].Timestamp) {
				finalResults[i], finalResults[j] = finalResults[j], finalResults[i]
			}
		}
	}

	winner := "None"
	winValue := "N/A"
	winPeriod := "N/A"
	winLatency := "N/A"

	rank := 1
	for _, res := range finalResults {
		latency := res.Timestamp.Sub(eventTime)
		latStr := fmt.Sprintf("+%.3fs", latency.Seconds())

		fmt.Printf("%-5s %-25s %-20s %-15s %s\n",
			getRankEmoji(rank), res.Source, res.Timestamp.Format("15:04:05.000"), latStr, res.Value)

		if rank == 1 {
			winner = res.Source
			winValue = res.Value
			winPeriod = res.Period
			winLatency = latStr
		}
		rank++
	}

	// Show pending
	for _, s := range scrapers {
		found := false
		for _, res := range finalResults {
			if res.Source == s.Name() {
				found = true
				break
			}
		}
		if !found {
			fmt.Printf("⏳    %-25s -                    Not detected    Pending\n", s.Name())
		}
	}

	fmt.Println("═══════════════════════════════════════════════════════════════════════")
	fmt.Printf("✅ Winner: %s\n", winner)
	fmt.Printf("📅 Updated Period: %s\n", winPeriod)
	fmt.Printf("📈 Rate: %s\n", winValue)
	fmt.Printf("⏱  Detection Latency: %s from event time\n", winLatency)
}

func getRankEmoji(rank int) string {
	switch rank {
	case 1:
		return "🥇"
	case 2:
		return "🥈"
	case 3:
		return "🥉"
	default:
		return fmt.Sprintf("%d.", rank)
	}
}
