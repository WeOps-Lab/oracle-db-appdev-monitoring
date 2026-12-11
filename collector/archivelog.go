package collector

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/prometheus/client_golang/prometheus"
	"strings"
	"time"
)

// scrapeArchivedInfo 归档日志空间信息
func (e *Exporter) scrapeArchivedInfo(db *sql.DB, ch chan<- prometheus.Metric) error {
	e.logger.Info("starting scrapeArchivedInfo")
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(e.config.QueryTimeout)*time.Second)
	defer cancel()
	var archiveStatus string
	if err := db.QueryRowContext(ctx, `select log_mode from v$database`).Scan(&archiveStatus); err != nil {
		return err
	}
	e.logger.Debug(fmt.Sprintf("archiveStatus: %v \n", archiveStatus))
	if strings.ToUpper(archiveStatus) != "ARCHIVELOG" {
		return nil
	}

	archDest := e.findArchDest(db)
	e.logger.Debug(fmt.Sprintf("archDest: %v \n", archDest))
	if archDest == "" {
		return nil
	}

	if strings.Contains(archDest, "+") {
		e.scrapeASMArchiveSpace(db, ch, archDest)
		return nil
	}
	e.scrapeFilesystemArchiveSpace(db, ch, archDest)
	return nil
}

func (e *Exporter) scrapeASMArchiveSpace(db *sql.DB, ch chan<- prometheus.Metric, archDest string) {
	diskgroup := strings.TrimPrefix(archDest, "+")
	if slash := strings.Index(diskgroup, "/"); slash >= 0 {
		diskgroup = diskgroup[:slash]
	}
	var name, state string
	var totalMb, freeMb float64
	query := "select NAME, state, total_MB, free_MB from v$asm_diskgroup where name = :1"
	if err := db.QueryRow(query, diskgroup).Scan(&name, &state, &totalMb, &freeMb); err != nil {
		e.logger.Error("query asm diskgroup for archive destination", "destination", archDest, "error", err)
		return
	}
	emitArchiveSpace(ch, name, totalMb*1024*1024, (totalMb-freeMb)*1024*1024)
}

func (e *Exporter) scrapeFilesystemArchiveSpace(db *sql.DB, ch chan<- prometheus.Metric, archDest string) {
	var name string
	var limit, used float64
	err := db.QueryRow(`select name, space_limit, space_used from v$recovery_file_dest`).Scan(&name, &limit, &used)
	if err != nil {
		if err != sql.ErrNoRows {
			e.logger.Error("query recovery file dest for archive destination", "destination", archDest, "error", err)
		}
		return
	}
	if normalizeArchivePath(name) != normalizeArchivePath(archDest) || limit <= 0 {
		e.logger.Debug("archive destination is outside the fast recovery area", "destination", archDest)
		return
	}
	emitArchiveSpace(ch, name, limit, used)
}

func normalizeArchivePath(path string) string {
	return strings.TrimRight(strings.TrimSpace(path), `/\`)
}

func emitArchiveSpace(ch chan<- prometheus.Metric, name string, totalBytes, usedBytes float64) {
	usage := 0.0
	if totalBytes > 0 {
		usage = usedBytes / totalBytes * 100
	}
	labels := prometheus.Labels{"diskgroup_name": name}
	ch <- prometheus.MustNewConstMetric(NewDesc("archived_log_total", "ArchivedLogTotalSize", nil, labels), prometheus.GaugeValue, totalBytes)
	ch <- prometheus.MustNewConstMetric(NewDesc("archived_log_used", "ArchivedLogUsedSize", nil, labels), prometheus.GaugeValue, usedBytes)
	ch <- prometheus.MustNewConstMetric(NewDesc("archived_log_usage_ratio", "ArchivedLogUsage", nil, labels), prometheus.GaugeValue, usage)
}

func (e *Exporter) findArchDest(db *sql.DB) string {
	var archiveStatus string
	if err := db.QueryRow(`SELECT destination from v$archive_dest where dest_id=1 and rownum=1`).Scan(&archiveStatus); err != nil {
		e.logger.Error(fmt.Sprintf("findArchDest query destination err: %v \n", err))
		return ""
	}
	e.logger.Debug(fmt.Sprintf("findArchDest archiveStatus: %s \n", archiveStatus))

	if archiveStatus == "USE_DB_RECOVERY_FILE_DEST" {
		if err := db.QueryRow(`select value from v$parameter where name = 'db_recovery_file_dest'`).Scan(&archiveStatus); err != nil {
			e.logger.Error(fmt.Sprintf("findArchDest query db_recovery_file_dest err: %v \n", err))
			return ""
		}
	}
	return archiveStatus
}

func NewDesc(name string, help string, label []string, dimensions prometheus.Labels) *prometheus.Desc {
	return prometheus.NewDesc(prometheus.BuildFQName(namespace, "", name),
		fmt.Sprintf("Gauge metric with %v", help), label, dimensions)
}
