package trajectory

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// errQuotaExceeded 表示目录已达容量上限、本条记录未写入。
var errQuotaExceeded = errors.New("trajectory quota exceeded")

// IsQuotaExceeded 判断错误是否为容量上限导致的跳过。
func IsQuotaExceeded(err error) bool {
	return errors.Is(err, errQuotaExceeded)
}

const (
	archiveExt  = ".tar.gz"
	dateLayout  = "2006-01-02"
	sessionGlob = "session_*.jsonl"
)

// ArchiveInfo 描述一个归档文件，用于 API 列表展示。
type ArchiveInfo struct {
	Name    string `json:"name"`     // 形如 2026-08-03.tar.gz
	Date    string `json:"date"`     // 形如 2026-08-03
	Size    int64  `json:"size"`     // 字节
	ModTime int64  `json:"mod_time"` // Unix 秒
}

// ArchiveResult 汇总一次打包操作的结果。
type ArchiveResult struct {
	Archives []string `json:"archives"` // 本次生成/更新的归档文件名
	Sessions int      `json:"sessions"` // 打包的会话文件数
	Pruned   []string `json:"pruned"`   // 因过期被删除的归档文件名
}

// ArchiveDaily 把不再活跃的会话文件按日期打包，并清理过期归档。
//
// 判定标准是文件的修改时间：修改日期早于今天的才会被打包，
// 今天仍在写入的会话保持原样。跨午夜的会话归到它最后活跃的那一天。
func ArchiveDaily(dir string, keepDays int) (ArchiveResult, error) {
	var result ArchiveResult

	dir = strings.TrimSpace(dir)
	if dir == "" {
		return result, fmt.Errorf("trajectory dir is empty")
	}

	sessionsDir := SessionsDir(dir)
	archivesDir := ArchivesDir(dir)
	if err := os.MkdirAll(archivesDir, 0o755); err != nil {
		return result, err
	}

	matches, err := filepath.Glob(filepath.Join(sessionsDir, sessionGlob))
	if err != nil {
		return result, err
	}

	// 按日期分组，同一天的会话文件进同一个包。
	today := time.Now().Format(dateLayout)
	byDate := make(map[string][]string)
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		date := info.ModTime().Format(dateLayout)
		if date >= today {
			// 今天（或时钟回拨导致的未来时间）仍可能被追加，留到下一次打包。
			continue
		}
		byDate[date] = append(byDate[date], path)
	}

	dates := make([]string, 0, len(byDate))
	for date := range byDate {
		dates = append(dates, date)
	}
	sort.Strings(dates)

	for _, date := range dates {
		files := byDate[date]
		sort.Strings(files)
		archived, err := archiveDate(archivesDir, date, files)
		if err != nil {
			return result, err
		}
		result.Archives = append(result.Archives, date+archiveExt)
		result.Sessions += archived
	}

	pruned, err := pruneExpiredArchives(archivesDir, keepDays)
	if err != nil {
		return result, err
	}
	result.Pruned = pruned

	return result, nil
}

// archiveDate 把一组会话文件打进 <date>.tar.gz，成功后删除原文件。
//
// 先写临时文件再 rename，避免打包中途失败留下半个损坏的归档。
// 同一天已存在归档时（比如手动触发过一次），把已有内容一并搬进新包，不丢数据。
func archiveDate(archivesDir, date string, files []string) (int, error) {
	target := filepath.Join(archivesDir, date+archiveExt)

	tmp, err := os.CreateTemp(archivesDir, "."+date+".*.tmp")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	// 出错路径上清掉临时文件；成功 rename 后这次 Remove 会失败，忽略即可。
	defer func() {
		tmp.Close()
		os.Remove(tmpPath)
	}()

	gzWriter := gzip.NewWriter(tmp)
	tarWriter := tar.NewWriter(gzWriter)

	var count int

	// 已有归档的内容先搬过来，保证重复打包同一天不会覆盖丢数据。
	existing, err := copyExistingArchive(tarWriter, target)
	if err != nil {
		return 0, err
	}
	count += existing

	for _, path := range files {
		if err := appendFileToTar(tarWriter, path); err != nil {
			return 0, err
		}
		count++
	}

	if err := tarWriter.Close(); err != nil {
		return 0, err
	}
	if err := gzWriter.Close(); err != nil {
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return 0, err
	}

	// 归档已经落盘，现在才删原始会话文件。
	for _, path := range files {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return count, err
		}
	}
	return count, nil
}

// copyExistingArchive 把已存在的归档内容转写进新的 tar，返回搬运的条目数。
func copyExistingArchive(dst *tar.Writer, path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		// 已有归档损坏时不阻塞本次打包，当作没有历史内容处理。
		return 0, nil
	}
	defer gzReader.Close()

	tarReader := tar.NewReader(gzReader)
	var count int
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, nil
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if err := dst.WriteHeader(header); err != nil {
			return count, err
		}
		if _, err := io.Copy(dst, tarReader); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// appendFileToTar 把单个会话文件写进 tar。
func appendFileToTar(dst *tar.Writer, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}

	size := info.Size()
	header := &tar.Header{
		Name:    filepath.Base(path),
		Mode:    0o644,
		Size:    size,
		ModTime: info.ModTime(),
		Format:  tar.FormatPAX,
	}
	if err := dst.WriteHeader(header); err != nil {
		return err
	}

	// 必须严格按头里声明的 size 写：打包当天仍在追加的会话时文件会变长，
	// 用无上限的 io.Copy 会多写出字节，导致整个 tar 结构错位。
	// 会话文件只追加不截断，所以按快照长度读到的一定是完整的若干行。
	written, err := io.Copy(dst, io.LimitReader(file, size))
	if err != nil {
		return err
	}
	if written < size {
		// 理论上不会发生（只追加），但 tar 头已声明长度，必须补齐否则包结构损坏。
		if _, err := dst.Write(make([]byte, size-written)); err != nil {
			return err
		}
	}
	return nil
}

// ListArchives 列出归档文件，按日期倒序（最新在前）。
func ListArchives(dir string) ([]ArchiveInfo, error) {
	entries, err := os.ReadDir(ArchivesDir(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return []ArchiveInfo{}, nil
		}
		return nil, err
	}

	archives := make([]ArchiveInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), archiveExt) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		archives = append(archives, ArchiveInfo{
			Name:    entry.Name(),
			Date:    strings.TrimSuffix(entry.Name(), archiveExt),
			Size:    info.Size(),
			ModTime: info.ModTime().Unix(),
		})
	}

	sort.Slice(archives, func(i, j int) bool {
		return archives[i].Name > archives[j].Name
	})
	return archives, nil
}

// DayInfo 描述某一天的轨迹数据，是网页列表的一行。
//
// 一天的数据可能处于两种状态：已被归档任务打成 tar.gz（Archived=true），
// 或仍是 sessions 目录里的散文件（今天的数据，以及归档任务还没轮到的隔日数据）。
// 两种状态对使用者是同一件事 —— 某一天的轨迹，都能直接下载。
type DayInfo struct {
	Date     string `json:"date"`     // 形如 2026-08-03
	Sessions int    `json:"sessions"` // 该天的会话文件数
	Size     int64  `json:"size"`     // 字节（归档态为压缩后大小）
	Archived bool   `json:"archived"` // 是否已打包
	ModTime  int64  `json:"mod_time"` // Unix 秒
}

// sessionFilesByDate 按修改日期把 sessions 目录里的散文件分组。
//
// 日期判定与 ArchiveDaily 一致，都用文件修改时间，因此列表里看到的分天
// 和归档任务将来打出的包是同一套划分。
func sessionFilesByDate(dir string) (map[string][]string, error) {
	matches, err := filepath.Glob(filepath.Join(SessionsDir(dir), sessionGlob))
	if err != nil {
		return nil, err
	}

	byDate := make(map[string][]string)
	for _, path := range matches {
		stat, err := os.Stat(path)
		if err != nil {
			continue
		}
		date := stat.ModTime().Format(dateLayout)
		byDate[date] = append(byDate[date], path)
	}
	for date := range byDate {
		sort.Strings(byDate[date])
	}
	return byDate, nil
}

// ListDays 列出所有可下载的天，最新在前。
//
// 归档产物和未归档的散文件合并成一个列表。理论上同一天不会同时存在两种形态
// （归档成功后原文件即被删除），真出现时以归档为准，另外把散文件数量并进去，
// 避免列表里同一天出现两行。
func ListDays(dir string) ([]DayInfo, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("trajectory dir is empty")
	}

	byDate := make(map[string]*DayInfo)

	archives, err := ListArchives(dir)
	if err != nil {
		return nil, err
	}
	for _, archive := range archives {
		byDate[archive.Date] = &DayInfo{
			Date:     archive.Date,
			Size:     archive.Size,
			Archived: true,
			ModTime:  archive.ModTime,
		}
	}

	sessionsByDate, err := sessionFilesByDate(dir)
	if err != nil {
		return nil, err
	}
	for date, files := range sessionsByDate {
		var size, modTime int64
		for _, path := range files {
			stat, err := os.Stat(path)
			if err != nil {
				continue
			}
			size += stat.Size()
			if unix := stat.ModTime().Unix(); unix > modTime {
				modTime = unix
			}
		}

		if existing, ok := byDate[date]; ok {
			// 同一天既有归档又有散文件：条目数相加，尺寸保留归档的压缩值。
			existing.Sessions += len(files)
			continue
		}
		byDate[date] = &DayInfo{
			Date:     date,
			Sessions: len(files),
			Size:     size,
			ModTime:  modTime,
		}
	}

	days := make([]DayInfo, 0, len(byDate))
	for _, info := range byDate {
		days = append(days, *info)
	}
	// 日期是定长格式，字典序倒序即最新在前。
	sort.Slice(days, func(i, j int) bool {
		return days[i].Date > days[j].Date
	})
	return days, nil
}

// StreamDay 把指定日期的轨迹打成 tar.gz 写入 w，返回打包的会话文件数。
//
// 已归档的天直接把归档文件原样输出；未归档的天现场打包散文件。
// 无论哪条路径都是只读的：不删除任何原文件，因此下载不影响后续正常归档。
func StreamDay(dir, date string, w io.Writer) (int, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0, fmt.Errorf("trajectory dir is empty")
	}
	if !isValidDate(date) {
		// 日期直接参与文件名拼接，必须严格校验，不能让请求参数构造出任意路径。
		return 0, fmt.Errorf("invalid date: %s", date)
	}

	// 优先走归档：已打包的天，原文件已经不存在了。
	archivePath := filepath.Join(ArchivesDir(dir), date+archiveExt)
	if file, err := os.Open(archivePath); err == nil {
		defer file.Close()
		if _, err := io.Copy(w, file); err != nil {
			return 0, err
		}
		return 1, nil
	} else if !os.IsNotExist(err) {
		return 0, err
	}

	byDate, err := sessionFilesByDate(dir)
	if err != nil {
		return 0, err
	}
	files := byDate[date]
	if len(files) == 0 {
		return 0, fmt.Errorf("no trajectories for %s", date)
	}
	return streamFiles(files, w)
}

// isValidDate 校验 YYYY-MM-DD 形式的日期。
//
// 用严格解析而不是字符白名单：既挡掉路径穿越，也挡掉 2026-13-45 这类非法日期。
func isValidDate(date string) bool {
	if len(date) != len(dateLayout) {
		return false
	}
	parsed, err := time.Parse(dateLayout, date)
	if err != nil {
		return false
	}
	// Parse 会接受 2026-8-3 之类的变体，回写一遍确保是规范形式。
	return parsed.Format(dateLayout) == date
}

// streamFiles 把给定文件打成 tar.gz 写入 w。
func streamFiles(files []string, w io.Writer) (int, error) {
	gzWriter := gzip.NewWriter(w)
	tarWriter := tar.NewWriter(gzWriter)

	var count int
	for _, path := range files {
		// 边写边被追加是正常情况：tar 头里的 Size 取快照时的大小，
		// appendFileToTar 按该长度截断，读到的仍是完整的若干行。
		if err := appendFileToTar(tarWriter, path); err != nil {
			if os.IsNotExist(err) {
				// 打包过程中被归档任务移走，跳过即可。
				continue
			}
			return count, err
		}
		count++
	}

	if err := tarWriter.Close(); err != nil {
		return count, err
	}
	return count, gzWriter.Close()
}

// pruneExpiredArchives 删除超过保留天数的归档，返回被删除的文件名。
func pruneExpiredArchives(archivesDir string, keepDays int) ([]string, error) {
	if keepDays <= 0 {
		return nil, nil
	}

	cutoff := time.Now().AddDate(0, 0, -keepDays).Format(dateLayout)

	entries, err := os.ReadDir(archivesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var pruned []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), archiveExt) {
			continue
		}
		// 归档名就是日期，字典序比较等价于时间比较。
		if strings.TrimSuffix(entry.Name(), archiveExt) >= cutoff {
			continue
		}
		if err := os.Remove(filepath.Join(archivesDir, entry.Name())); err != nil && !os.IsNotExist(err) {
			return pruned, err
		}
		pruned = append(pruned, entry.Name())
	}
	return pruned, nil
}

// pruneOldestArchives 从最旧的归档开始删，直到腾出 needed 字节，返回实际释放量。
func pruneOldestArchives(archivesDir string, needed int64) (int64, error) {
	if needed <= 0 {
		return 0, nil
	}

	entries, err := os.ReadDir(archivesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}

	type candidate struct {
		name string
		size int64
	}
	candidates := make([]candidate, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), archiveExt) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		candidates = append(candidates, candidate{name: entry.Name(), size: info.Size()})
	}

	// 名字是日期，升序即最旧优先。
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].name < candidates[j].name
	})

	var freed int64
	for _, c := range candidates {
		if freed >= needed {
			break
		}
		if err := os.Remove(filepath.Join(archivesDir, c.name)); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return freed, err
		}
		freed += c.size
	}
	return freed, nil
}

// Clear 删除目录下所有会话文件和归档。
func Clear(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("trajectory dir is empty")
	}
	for _, sub := range []string{SessionsDir(dir), ArchivesDir(dir)} {
		if err := os.RemoveAll(sub); err != nil {
			return err
		}
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return err
		}
	}
	return nil
}
