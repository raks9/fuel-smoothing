package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Konfigurasi InfluxDB
const (
	HOST     = "localhost"
	DATABASE = "fueldata_rakha"
	USERNAME = "grafana"
	PASSWORD = "grafana123"
)

// PENGATURAN FILTER
const (
	WINDOW_SIZE = 25 // Ukuran window untuk median
	THRESHOLD   = 30 // Batas deteksi anomali
)

// PENGATURAN DETEKSI REFUELING (DISEDERHANAKAN - HAPUS MIN_RATE)
const (
	REFUEL_WINDOW_SECONDS   = 3600 // Window 24 jam (untuk data sparse)
	REFUEL_MIN_INCREASE     = 25.0 // Minimal kenaikan 40 liter
	REFUEL_STABLE_DURATION  = 3600 // Durasi stabil setelah refuel (1 jam untuk data sparse)
	REFUEL_STABLE_TOLERANCE = 15.0 // Toleransi ±15 liter untuk dianggap stabil
)

// PENGATURAN DETEKSI PENCURIAN
const (
	THEFT_WINDOW_SECONDS   = 3600 // Window 1 jam
	THEFT_MIN_DECREASE     = 40.0 // Minimal penurunan 40 liter (dicuri)
	THEFT_MIN_RATE         = 5.0  // Minimal rate 5 liter/menit (terlalu cepat = pencurian)
	THEFT_MAX_NORMAL_RATE  = 3.0  // Maksimal konsumsi normal 3 liter/menit
	THEFT_STABLE_DURATION  = 120  // Durasi stabil setelah pencurian (2 menit)
	THEFT_STABLE_TOLERANCE = 2.0  // Toleransi ±2 liter untuk dianggap stabil
)

// Traxy API Configuration
const (
	TRAXY_BASE_URL = "https://hki.traxy.id"
	ENDPOINT       = "/api/history_summary_chart"
)

// Utility functions
func median(data []float64) float64 {
	dataCopy := make([]float64, len(data))
	copy(dataCopy, data)
	sort.Float64s(dataCopy)

	n := len(dataCopy)
	if n%2 == 0 {
		return (dataCopy[n/2-1] + dataCopy[n/2]) / 2
	}
	return dataCopy[n/2]
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// Fetch data dari Traxy API
func fetchDataFromTraxy() ([]float64, []time.Time, error) {
	fmt.Println("Mengambil data dari Traxy API...")

	client := &http.Client{
		Timeout: 30 * time.Second,
	}

	url := TRAXY_BASE_URL + ENDPOINT
	fmt.Printf("POST ke URL: %s\n", url)

	// Buat multipart form data
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	// Form fields - sesuaikan dengan yang benar dari Network tab
	writer.WriteField("dari", "2025-08-12 00:00:00")
	writer.WriteField("sampai", "2025-09-12 23:59:59")
	writer.WriteField("asset_id", "AST2024122313410615")

	writer.Close()

	req, err := http.NewRequest("POST", url, &buf)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create request: %v", err)
	}

	// Set headers sesuai dengan yang di Network tab
	req.Header.Set("Accept", "text/plain, */*; q=0.01")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
	req.Header.Set("Accept-Language", "id-ID,id;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Connection", "keep-alive")
	req.Header.Set("Content-Type", writer.FormDataContentType())

	// PENTING: Update cookie ini dari browser Anda yang terbaru
	req.Header.Set("Cookie", "SQUASHNMS=MTc1ODg2MDA5OHxOd3dBTkZCQ1NqUkxWbEpNU1U1T1RFOVBRVFUwUjBwQlJsbGFWMHhQTjBWWVRVODNSMFJIUzFOVFNWWklOVkpZVjBreU1scFZNMEU9fP9EkVRkFKbi9jrJPFGz2Ix1FpyUXDvaqJ9d_0GV9sko")

	req.Header.Set("Origin", "https://hki.traxy.id")
	req.Header.Set("Referer", "https://hki.traxy.id/monitoring/map_view_iframe?id=AST2024122313410615")
	req.Header.Set("Sec-CH-UA", `"Chromium";v="140", "Not=A?Brand";v="24", "Google Chrome";v="140"`)
	req.Header.Set("Sec-CH-UA-Mobile", "?0")
	req.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")

	fmt.Println("Sending POST request...")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch data: %v", err)
	}
	defer resp.Body.Close()

	fmt.Printf("Response Status: %s\n", resp.Status)

	// Handle gzip response
	var body []byte
	if strings.Contains(resp.Header.Get("Content-Encoding"), "gzip") {
		fmt.Println("Response is gzipped, decompressing...")
		gzReader, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create gzip reader: %v", err)
		}
		defer gzReader.Close()

		body, err = io.ReadAll(gzReader)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read gzipped response: %v", err)
		}
	} else {
		body, err = io.ReadAll(resp.Body)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read response: %v", err)
		}
	}

	// Parse JSON response
	var jsonData map[string]interface{}
	err = json.Unmarshal(body, &jsonData)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse JSON: %v", err)
	}

	// Extract fuel data dan timestamps dari struktur JSON
	var fuelData []float64
	var timestamps []time.Time

	if data, exists := jsonData["data"]; exists {
		if dataMap, ok := data.(map[string]interface{}); ok {
			// Extract fuel data dari datasets[1].data (FUEL ADA DI INDEX 1!)
			if datasets, exists := dataMap["datasets"]; exists {
				if datasetsArray, ok := datasets.([]interface{}); ok && len(datasetsArray) > 1 {
					// datasets[0] = speed data
					// datasets[1] = fuel data ← INI YANG KITA MAU!
					if dataset, ok := datasetsArray[1].(map[string]interface{}); ok {
						if dataArray, exists := dataset["data"]; exists {
							if values, ok := dataArray.([]interface{}); ok {
								for _, val := range values {
									if fuelVal, ok := val.(float64); ok {
										fuelData = append(fuelData, fuelVal)
									}
								}
								fmt.Printf("Extracted %d fuel data points from datasets[1]\n", len(fuelData))
							}
						}
					}
				} else {
					fmt.Println("Error: Need at least 2 datasets, fuel data should be in datasets[1]")
				}
			}

			// Extract timestamps dari data.xData (level yang sama dengan datasets)
			if xdata, exists := dataMap["xData"]; exists {
				if xdataArray, ok := xdata.([]interface{}); ok {
					fmt.Printf("Found %d timestamps in xData\n", len(xdataArray))

					for _, xval := range xdataArray {
						if timestampNum, ok := xval.(float64); ok {
							// Unix timestamp dalam milliseconds, convert ke seconds
							timestamp := time.Unix(int64(timestampNum/1000), int64(timestampNum)%1000*1000000)
							timestamps = append(timestamps, timestamp)
						}
					}

					if len(timestamps) > 0 {
						fmt.Printf("Successfully parsed timestamps from %s to %s\n",
							timestamps[0].Format("2006-01-02 15:04:05"),
							timestamps[len(timestamps)-1].Format("2006-01-02 15:04:05"))
					}
				} else {
					fmt.Printf("xData exists but not array: %T\n", xdata)
				}
			} else {
				fmt.Println("No 'xData' field found in data level")
			}
		}
	}

	// Generate timestamps jika tidak ada di response
	if len(timestamps) == 0 && len(fuelData) > 0 {
		fmt.Println("No timestamps in response, generating dummy timestamps...")
		startTime := time.Now().Add(-time.Duration(len(fuelData)) * time.Second)
		for i := 0; i < len(fuelData); i++ {
			timestamps = append(timestamps, startTime.Add(time.Duration(i)*time.Second))
		}
	}

	fmt.Printf("Berhasil mengambil %d data points dari Traxy\n", len(fuelData))
	return fuelData, timestamps, nil
}

// Cleaning data
func cleanData(data []float64) []float64 {
	fmt.Println("Membersihkan data...")
	cleaned := make([]float64, len(data))
	anomalies := 0

	for i := 0; i < len(data); i++ {
		start := max(0, i-WINDOW_SIZE/2)
		end := min(len(data), i+WINDOW_SIZE/2+1)
		window := data[start:end]

		medianVal := median(window)

		if abs(data[i]-medianVal) > THRESHOLD {
			cleaned[i] = medianVal
			anomalies++
			fmt.Printf("  Anomali index %d: %.1f -> %.1f\n", i, data[i], medianVal)
		} else {
			cleaned[i] = data[i]
		}
	}

	fmt.Printf("Selesai. Anomali ditemukan: %d\n", anomalies)
	return cleaned
}

// Deteksi refueling dan pencurian berdasarkan TIMESTAMP
func detectFuelEvents(data []float64, timestamps []time.Time) []string {
	fmt.Println("Mendeteksi refueling dan pencurian berdasarkan timestamp...")
	modes := make([]string, len(data))

	// Initialize semua sebagai "normal"
	for i := range modes {
		modes[i] = "normal"
	}

	if len(timestamps) != len(data) {
		fmt.Println("Warning: timestamps dan data length tidak sama, skip detection")
		return modes
	}

	refuelCount := 0
	theftCount := 0

	// Deteksi REFUELING (DISEDERHANAKAN - TANPA CEK RATE!)
	fmt.Println("\n[REFUELING DETECTION - SIMPLIFIED]")
	for i := 0; i < len(data); i++ {
		currentTime := timestamps[i]
		currentLevel := data[i]

		for j := i + 1; j < len(data); j++ {
			timeDiff := timestamps[j].Sub(currentTime).Seconds()

			if timeDiff > float64(REFUEL_WINDOW_SECONDS) {
				break
			}

			levelDiff := data[j] - currentLevel

			// Deteksi refueling: kenaikan >= 40L (TANPA CEK RATE!)
			if levelDiff >= REFUEL_MIN_INCREASE {
				// Validasi: cek apakah setelah j ada data yang stabil
				isStable := true // Default stabil (jika tidak ada data setelah j)

				for k := j + 1; k < len(data); k++ {
					stableTimeDiff := timestamps[k].Sub(timestamps[j]).Seconds()

					// Cek hanya dalam window stability
					if stableTimeDiff > float64(REFUEL_STABLE_DURATION) {
						break // Keluar dari loop, tetap stabil
					}

					// Jika turun > tolerance dalam durasi stabil, berarti tidak stabil
					if data[j]-data[k] > REFUEL_STABLE_TOLERANCE {
						isStable = false
						break
					}
				}

				if isStable {
					for k := i; k <= j; k++ {
						modes[k] = "refuel"
					}

					refuelCount++
					fmt.Printf("  Refueling terdeteksi: index %d-%d, time %s->%s (%.0f detik = %.1f jam)\n",
						i, j,
						timestamps[i].Format("15:04:05"),
						timestamps[j].Format("15:04:05"),
						timeDiff, timeDiff/3600)
					fmt.Printf("    Level: %.1f->%.1f L (gain: +%.1f L)\n",
						currentLevel, data[j], levelDiff)

					i = j
					break
				}
			}
		}
	}

	// Deteksi PENCURIAN (penurunan fuel)
	fmt.Println("\n[THEFT DETECTION]")
	for i := 0; i < len(data); i++ {
		if modes[i] == "refuel" {
			continue
		}

		currentTime := timestamps[i]
		currentLevel := data[i]

		for j := i + 1; j < len(data); j++ {
			if modes[j] == "refuel" {
				continue
			}

			timeDiff := timestamps[j].Sub(currentTime).Seconds()

			if timeDiff > float64(THEFT_WINDOW_SECONDS) {
				break
			}

			// Skip jika tidak ada selisih waktu
			if timeDiff < 1 {
				continue
			}

			levelDiff := currentLevel - data[j] // Penurunan (positif = kehilangan)
			rate := (levelDiff / timeDiff) * 60 // Liter per menit (positif = turun)

			// Deteksi pencurian: penurunan >= 40L DAN rate >= 5L/menit (lebih cepat dari konsumsi normal)
			if levelDiff >= THEFT_MIN_DECREASE && rate >= THEFT_MIN_RATE {
				// Validasi: cek apakah setelah j ada data stabil
				isStable := false
				for k := j + 1; k < len(data); k++ {
					stableTimeDiff := timestamps[k].Sub(timestamps[j]).Seconds()

					if stableTimeDiff <= float64(THEFT_STABLE_DURATION) {
						if abs(data[k]-data[j]) <= THEFT_STABLE_TOLERANCE {
							isStable = true
						} else {
							isStable = false
							break
						}
					} else {
						break
					}
				}

				if isStable {
					for k := i; k <= j; k++ {
						if modes[k] != "refuel" {
							modes[k] = "theft"
						}
					}

					theftCount++
					fmt.Printf("  Pencurian terdeteksi: index %d-%d, time %s->%s (%.0f detik)\n",
						i, j,
						timestamps[i].Format("15:04:05"),
						timestamps[j].Format("15:04:05"),
						timeDiff)
					fmt.Printf("    Level: %.1f->%.1f L (loss: -%.1f L, rate: %.2f L/menit)\n",
						currentLevel, data[j], levelDiff, rate)

					i = j
					break
				}
			}
		}
	}

	fmt.Printf("\nTotal periode refueling terdeteksi: %d\n", refuelCount)
	fmt.Printf("Total periode pencurian terdeteksi: %d\n", theftCount)
	return modes
}

// Kirim data ke InfluxDB
func sendToInfluxDB(rawData []float64, cleanedData []float64, modes []string, timestamps []time.Time) error {
	fmt.Println("Mengirim data ke InfluxDB...")

	// Send raw data (data mentah tanpa cleaning)
	err := sendBatchToInflux("data_hki", rawData, nil, timestamps)
	if err != nil {
		return fmt.Errorf("failed to send raw data: %v", err)
	}

	// Send clean data (data yang sudah di-cleaning + modes)
	err = sendBatchToInflux("data_hki_clean", cleanedData, modes, timestamps)
	if err != nil {
		return fmt.Errorf("failed to send clean data: %v", err)
	}

	return nil
}

func sendBatchToInflux(measurement string, data []float64, modes []string, timestamps []time.Time) error {
	batchSize := 100
	totalBatches := (len(data) + batchSize - 1) / batchSize

	for batch := 0; batch < totalBatches; batch++ {
		start := batch * batchSize
		end := min(len(data), start+batchSize)

		if batch%20 == 0 {
			fmt.Printf("  %s batch %d/%d\n", measurement, batch+1, totalBatches)
		}

		var lines []string
		for i := start; i < end; i++ {
			var timestamp time.Time
			if i < len(timestamps) {
				timestamp = timestamps[i]
			} else {
				// Fallback jika tidak ada timestamp
				timestamp = time.Now().Add(-time.Duration(len(data)-i) * time.Second)
			}

			if measurement == "data_hki_clean" && modes != nil && i < len(modes) {
				mode := modes[i]
				status := 1 // default normal
				if mode == "theft" {
					status = 0 // dicuri
				} else if mode == "refuel" {
					status = 2 // refueling
				}
				line := fmt.Sprintf("%s,mode=%s level=%s,status=%d %d",
					measurement, mode, strconv.FormatFloat(data[i], 'f', 1, 64), status, timestamp.Unix())
				lines = append(lines, line)
			} else {
				line := fmt.Sprintf("%s level=%s %d",
					measurement, strconv.FormatFloat(data[i], 'f', 1, 64), timestamp.Unix())
				lines = append(lines, line)
			}
		}

		lineProtocol := strings.Join(lines, "\n")
		tmpFile := fmt.Sprintf("/tmp/%s_batch_%d.txt", measurement, batch)

		cmd := exec.Command("sh", "-c",
			fmt.Sprintf("echo '%s' > %s && curl -s -XPOST 'http://%s:8086/write?db=%s&u=%s&p=%s&precision=s' --data-binary @%s && rm %s",
				strings.ReplaceAll(lineProtocol, "'", "'\"'\"'"),
				tmpFile, HOST, DATABASE, USERNAME, PASSWORD, tmpFile, tmpFile))

		_, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("batch %d failed: %v", batch+1, err)
		}

		time.Sleep(10 * time.Millisecond)
	}

	fmt.Printf("Berhasil kirim %d points ke %s\n", len(data), measurement)

	// Verifikasi database
	verifyCmd := exec.Command("sh", "-c",
		fmt.Sprintf("curl -sG 'http://%s:8086/query?db=%s&u=%s&p=%s' --data-urlencode 'q=SELECT COUNT(*) FROM \"%s\"'",
			HOST, DATABASE, USERNAME, PASSWORD, measurement))

	verifyOutput, err := verifyCmd.CombinedOutput()
	if err == nil {
		var result map[string]interface{}
		if json.Unmarshal(verifyOutput, &result) == nil {
			if results, ok := result["results"].([]interface{}); ok && len(results) > 0 {
				if firstResult, ok := results[0].(map[string]interface{}); ok {
					if series, ok := firstResult["series"].([]interface{}); ok && len(series) > 0 {
						if firstSeries, ok := series[0].(map[string]interface{}); ok {
							if values, ok := firstSeries["values"].([]interface{}); ok && len(values) > 0 {
								if valueRow, ok := values[0].([]interface{}); ok && len(valueRow) > 1 {
									if count, ok := valueRow[1].(float64); ok {
										fmt.Printf("Verifikasi: %d points tersimpan di database '%s'\n", int(count), measurement)
									}
								}
							}
						}
					}
				}
			}
		}
	}

	return nil
}

func main() {
	fmt.Println("=== TRAXY FUEL DATA PROCESSOR ===")
	fmt.Println("Mengambil data langsung dari Traxy API")
	fmt.Printf("Cleaning: window=%d, threshold=%d\n", WINDOW_SIZE, THRESHOLD)
	fmt.Printf("Refueling: min_increase=%.1f L (TANPA CEK RATE - untuk data sparse)\n", REFUEL_MIN_INCREASE)
	fmt.Printf("Refueling stability: duration=%d detik, tolerance=±%.1f L\n", REFUEL_STABLE_DURATION, REFUEL_STABLE_TOLERANCE)
	fmt.Printf("Theft: min_decrease=%.1f L, min_rate=%.1f L/menit (konsumsi normal max %.1f L/menit)\n\n", THEFT_MIN_DECREASE, THEFT_MIN_RATE, THEFT_MAX_NORMAL_RATE)

	// Ambil data dari Traxy API
	rawData, timestamps, err := fetchDataFromTraxy()
	if err != nil {
		log.Fatalf("Error fetching data from Traxy: %v", err)
	}

	if len(rawData) == 0 {
		log.Fatalf("No data received from Traxy API")
	}

	// Clean data
	fmt.Println("\nProcessing data...")
	cleanedData := cleanData(rawData)

	// Detect refueling and theft
	modes := detectFuelEvents(cleanedData, timestamps)

	// Statistik
	refuelCount := 0
	theftCount := 0
	normalCount := 0
	for _, mode := range modes {
		if mode == "refuel" {
			refuelCount++
		} else if mode == "theft" {
			theftCount++
		} else {
			normalCount++
		}
	}

	fmt.Printf("\n=== STATISTIK ===\n")
	fmt.Printf("Total data: %d points\n", len(rawData))
	fmt.Printf("Mode normal: %d points (%.1f%%) - status=1\n", normalCount, float64(normalCount)/float64(len(modes))*100)
	fmt.Printf("Mode theft: %d points (%.1f%%) - status=0\n", theftCount, float64(theftCount)/float64(len(modes))*100)
	fmt.Printf("Mode refuel: %d points (%.1f%%) - status=2\n", refuelCount, float64(refuelCount)/float64(len(modes))*100)

	// Kirim ke InfluxDB langsung
	fmt.Printf("\n=== SENDING TO INFLUXDB ===\n")
	err = sendToInfluxDB(rawData, cleanedData, modes, timestamps)
	if err != nil {
		log.Fatalf("Error sending to InfluxDB: %v", err)
	}

	fmt.Printf("\n=== SELESAI ===\n")
	fmt.Printf("Data berhasil dikirim ke InfluxDB!\n")
	fmt.Printf("Data tersedia di Grafana:\n")
	fmt.Printf("- data_hki (raw data dari Traxy)\n")
	fmt.Printf("- data_hki_clean (cleaned data + refuel detection)\n")
}
