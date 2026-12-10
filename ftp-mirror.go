package main

import (
	"bytes"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jlaffaye/ftp"
	ignore "github.com/sabhiram/go-gitignore"
)

type Config struct {
	Host       string
	User       string
	Password   string
	LocalDir   string
	RemoteDir  string
	IgnoreFile string
	TLSMode    string
	Insecure   bool
	DryRun     bool
}

func main() {
	cfg := Config{}
	flag.StringVar(&cfg.Host, "host", "", "FTP/FTPSサーバーのホストとポート (例: ftp.example.com:21)")
	flag.StringVar(&cfg.User, "user", "anonymous", "FTPユーザー名")
	flag.StringVar(&cfg.Password, "pass", "anonymous", "FTPパスワード")
	flag.StringVar(&cfg.LocalDir, "local", "", "ローカルディレクトリ")
	flag.StringVar(&cfg.RemoteDir, "remote", "", "リモートディレクトリ")
	flag.StringVar(&cfg.IgnoreFile, "ignore", "", ".gitignoreファイルのパス (未指定時は .\\.gitignore)")
	flag.StringVar(&cfg.TLSMode, "tls", "none", "TLSモード: none | explicit | implicit")
	flag.BoolVar(&cfg.Insecure, "insecure", false, "TLS検証をスキップ（自己署名証明書など）")
	flag.BoolVar(&cfg.DryRun, "dry-run", false, "実際のファイル操作を行わず動作のみ表示する")
	
	flag.Usage = func() {
		fmt.Println("Usage: ftp-mirror [options]")
		fmt.Println("options:")
		fmt.Println("  -host ホスト名:ポート番号")
		fmt.Println("  -user ユーザー名")
		fmt.Println("  -pass パスワード")
		fmt.Println("  -local ローカルフォルダ")
		fmt.Println("  -remote リモートフォルダ")
		fmt.Println("  -ignore .gitignoreのパス // default=./.gitignore")
		fmt.Println("  -tls {none | explicit | implicit} // default=none")
		fmt.Println("  -insecure {true | false} // default=false")
		fmt.Println("  -dry-run {true | false} // default=false")
	}

	flag.Parse()

	if cfg.Host == "" || cfg.LocalDir == "" || cfg.RemoteDir == "" {
		flag.Usage()
		os.Exit(1)
	}

	absLocalDir, err := filepath.Abs(cfg.LocalDir)
	if err != nil {
		log.Fatalf("ローカルパスの解決に失敗しました: %v", err)
	}
	cfg.LocalDir = absLocalDir

	// .gitignore の読み込み
	ignorer := loadGitIgnore(cfg.LocalDir, cfg.IgnoreFile)

	// ローカルファイルの走査
	log.Printf("ローカルディレクトリをスキャン中: %s", cfg.LocalDir)
	localFiles, localDirs, err := scanLocal(cfg.LocalDir, ignorer)
	if err != nil {
		log.Fatalf("ローカルスキャンエラー: %v", err)
	}
	log.Printf("対象ファイル数: %d, ディレクトリ数: %d", len(localFiles), len(localDirs))

	// FTP / FTPS サーバーへ接続
	dialOpts, err := buildDialOptions(cfg)
	if err != nil {
		log.Fatalf("接続オプション設定エラー: %v", err)
	}

	log.Printf("サーバーへ接続中: %s (TLSモード: %s, InsecureSkipVerify: %v)", cfg.Host, cfg.TLSMode, cfg.Insecure)
	conn, err := ftp.Dial(cfg.Host, dialOpts...)
	if err != nil {
		log.Fatalf("FTP接続エラー: %v", err)
	}
	defer func() {
		if err := conn.Quit(); err != nil {
			log.Printf("FTP切断時の警告: %v", err)
		}
	}()

	if err := conn.Login(cfg.User, cfg.Password); err != nil {
		log.Fatalf("FTPログインエラー: %v", err)
	}

	// リモートの基準ディレクトリを作成・確認
	remoteBase := normalizeRemotePath(cfg.RemoteDir)
	if err := ensureRemoteDir(conn, remoteBase, cfg.DryRun); err != nil {
		log.Fatalf("リモート基準ディレクトリの作成エラー: %v", err)
	}

	// 1. リモート側ディレクトリの作成（階層の浅い順）
	sort.Strings(localDirs)
	for _, relDir := range localDirs {
		rDir := path.Join(remoteBase, relDir)
		if err := ensureRemoteDir(conn, rDir, cfg.DryRun); err != nil {
			log.Fatalf("リモートディレクトリ作成エラー (%s): %v", rDir, err)
		}
	}

	// 2. ファイルのアップロード（タイムスタンプ比較 & CRLF->LF変換 & MFMT設定）
	for relPath, localInfo := range localFiles {
		localFullPath := filepath.Join(cfg.LocalDir, filepath.FromSlash(relPath))
		remoteFullPath := path.Join(remoteBase, relPath)

		needUpload, reason := shouldUpload(conn, localInfo.ModTime(), remoteFullPath)
		if !needUpload {
			continue
		}

		log.Printf("[UPLOAD] %s (%s)", relPath, reason)
		if !cfg.DryRun {
			if err := uploadFileWithLF(conn, localFullPath, remoteFullPath, localInfo.ModTime()); err != nil {
				log.Printf("アップロード失敗 (%s): %v", relPath, err)
			}
		}
	}

	// 3. リモートのみに存在するファイル・ディレクトリの削除
	log.Println("リモートの不要なファイル・ディレクトリを確認中...")
	if err := cleanupRemote(conn, remoteBase, localFiles, localDirs, cfg.DryRun); err != nil {
		log.Printf("リモートクリーンアップエラー: %v", err)
	}

	log.Println("ミラーリング処理が完了しました。")
}

// buildDialOptions は TLS モードに応じた ftp.DialOption を組み立てます
func buildDialOptions(cfg Config) ([]ftp.DialOption, error) {
	opts := []ftp.DialOption{
		ftp.DialWithTimeout(15 * time.Second),
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.TLSMode))
	switch mode {
	case "none", "":
		return opts, nil
	case "explicit", "implicit":
		hostOnly := cfg.Host
		if h, _, err := net.SplitHostPort(cfg.Host); err == nil {
			hostOnly = h
		}

		tlsCfg := &tls.Config{
			ServerName:         hostOnly,
			InsecureSkipVerify: cfg.Insecure,
			MinVersion:         tls.VersionTLS12,
		}

		if mode == "explicit" {
			opts = append(opts, ftp.DialWithExplicitTLS(tlsCfg))
		} else {
			opts = append(opts, ftp.DialWithTLS(tlsCfg))
		}
		return opts, nil
	default:
		return nil, fmt.Errorf("未対応の -tls-mode です: %s (none, explicit, implicit のいずれかを指定してください)", cfg.TLSMode)
	}
}

// loadGitIgnore は .gitignore ファイルを読み込みます
func loadGitIgnore(localDir, customIgnorePath string) *ignore.GitIgnore {
	targetPath := customIgnorePath
	if targetPath == "" {
		defaultPath := filepath.Join(localDir, ".gitignore")
		if _, err := os.Stat(defaultPath); err == nil {
			targetPath = defaultPath
		}
	}

	if targetPath != "" {
		ign, err := ignore.CompileIgnoreFile(targetPath)
		if err != nil {
			log.Printf("警告: ignoreファイルの読み込みに失敗しました (%s): %v", targetPath, err)
			return nil
		}
		log.Printf("除外ルールを読み込みました: %s", targetPath)
		return ign
	}
	return nil
}

// scanLocal はローカルフォルダを再帰的にスキャンし、スラッシュ区切りの相対パスで一覧を返します
func scanLocal(rootDir string, ignorer *ignore.GitIgnore) (map[string]os.FileInfo, []string, error) {
	files := make(map[string]os.FileInfo)
	var dirs []string

	err := filepath.Walk(rootDir, func(currentPath string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if currentPath == rootDir {
			return nil
		}

		relWinPath, err := filepath.Rel(rootDir, currentPath)
		if err != nil {
			return err
		}
		// Windowsの '\' を '/' に統一
		relSlashPath := filepath.ToSlash(relWinPath)

		// .git フォルダ自体はデフォルトで無視（必要に応じて調整可）
		if relSlashPath == ".git" || strings.HasPrefix(relSlashPath, ".git/") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		// .gitignore 判定（ディレクトリの場合は末尾に / を付けて判定精度を高める）
		if ignorer != nil {
			checkPath := relSlashPath
			if info.IsDir() {
				checkPath += "/"
			}
			if ignorer.MatchesPath(checkPath) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}

		if info.IsDir() {
			dirs = append(dirs, relSlashPath)
		} else if info.Mode().IsRegular() {
			files[relSlashPath] = info
		}
		return nil
	})

	return files, dirs, err
}

// shouldUpload は MDTM を使ってリモートのタイムスタンプを取得し、ローカルの方が新しいか判定します
func shouldUpload(conn *ftp.ServerConn, localModTime time.Time, remotePath string) (bool, string) {
	remoteModTime, err := conn.GetTime(remotePath) // MDTM コマンドを実行
	if err != nil {
		// ファイルが存在しない、または取得できない場合は新規アップロード
		return true, "新規ファイル"
	}

	// FTPのタイムスタンプは秒単位のため、1秒未満の誤差を切り捨ててUTCで比較
	localSec := localModTime.UTC().Truncate(time.Second)
	remoteSec := remoteModTime.UTC().Truncate(time.Second)

	if localSec.After(remoteSec) {
		return true, fmt.Sprintf("更新あり (Local: %s > Remote: %s)", localSec.Format("2006-01-02 15:04:05"), remoteSec.Format("2006-01-02 15:04:05"))
	}

	return false, ""
}

// uploadFileWithLF はテキストファイルの CRLF を LF に変換してアップロードし、MFMT でタイムスタンプを同期します
func uploadFileWithLF(conn *ftp.ServerConn, localPath, remotePath string, modTime time.Time) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()

	// 先頭8KBを読み込んでバイナリかテキストか簡易判定
	header := make([]byte, 8192)
	n, err := f.Read(header)
	if err != nil && err != io.EOF {
		return err
	}
	header = header[:n]

	// ファイルシークを先頭に戻す
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}

	var uploadReader io.Reader
	if isBinary(header) {
		// バイナリファイルはそのままストリーミング転送
		uploadReader = f
	} else {
		// テキストファイルは読み込んで CRLF (\r\n) を LF (\n) に変換
		rawBytes, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		converted := bytes.ReplaceAll(rawBytes, []byte("\r\n"), []byte("\n"))
		uploadReader = bytes.NewReader(converted)
	}

	// アップロード実行
	if err := conn.Stor(remotePath, uploadReader); err != nil {
		return fmt.Errorf("STOR失敗: %w", err)
	}

	// MFMT コマンドでリモートの更新日時をローカルと一致させる
	if err := conn.SetTime(remotePath, modTime.UTC()); err != nil {
		return fmt.Errorf("MFMT(タイムスタンプ設定)失敗: %w", err)
	}

	return nil
}

// isBinary はバイト列に NULL バイト (0x00) が含まれるかでバイナリ判定を行います
func isBinary(data []byte) bool {
	return bytes.IndexByte(data, 0) != -1
}

// cleanupRemote はリモートを再帰的に走査し、ローカルに存在しないファイルやディレクトリを削除します
func cleanupRemote(conn *ftp.ServerConn, remoteBase string, localFiles map[string]os.FileInfo, localDirs []string, dryRun bool) error {
	localDirSet := make(map[string]bool)
	for _, d := range localDirs {
		localDirSet[d] = true
	}

	var dirsToDelete []string

	var walkRemote func(currentRemoteDir, relPrefix string) error
	walkRemote = func(currentRemoteDir, relPrefix string) error {
		entries, err := conn.List(currentRemoteDir)
		if err != nil {
			return err
		}

		for _, entry := range entries {
			if entry.Name == "." || entry.Name == ".." {
				continue
			}

			var relSlashPath string
			if relPrefix == "" {
				relSlashPath = entry.Name
			} else {
				relSlashPath = relPrefix + "/" + entry.Name
			}
			fullRemotePath := path.Join(currentRemoteDir, entry.Name)

			if entry.Type == ftp.EntryTypeFolder {
				// サブディレクトリを先に再帰走査（ボトムアップで削除するため）
				if err := walkRemote(fullRemotePath, relSlashPath); err != nil {
					return err
				}
				if !localDirSet[relSlashPath] {
					dirsToDelete = append(dirsToDelete, fullRemotePath)
				}
			} else if entry.Type == ftp.EntryTypeFile {
				if _, exists := localFiles[relSlashPath]; !exists {
					log.Printf("[DELETE FILE] %s", relSlashPath)
					if !dryRun {
						if err := conn.Delete(fullRemotePath); err != nil {
							log.Printf("ファイル削除失敗 (%s): %v", fullRemotePath, err)
						}
					}
				}
			}
		}
		return nil
	}

	if err := walkRemote(remoteBase, ""); err != nil {
		return err
	}

	// 空になった不要ディレクトリを削除
	for _, rDir := range dirsToDelete {
		log.Printf("[DELETE DIR] %s", rDir)
		if !dryRun {
			if err := conn.RemoveDir(rDir); err != nil {
				log.Printf("ディレクトリ削除失敗 (%s): %v", rDir, err)
			}
		}
	}

	return nil
}

// ensureRemoteDir はリモートディレクトリが存在しない場合に階層ごとに作成します
func ensureRemoteDir(conn *ftp.ServerConn, targetDir string, dryRun bool) error {
	if targetDir == "/" || targetDir == "." || targetDir == "" {
		return nil
	}

	parts := strings.Split(strings.TrimPrefix(targetDir, "/"), "/")
	current := ""
	if strings.HasPrefix(targetDir, "/") {
		current = "/"
	}

	for _, part := range parts {
		if part == "" {
			continue
		}
		if current == "/" {
			current = "/" + part
		} else if current == "" {
			current = part
		} else {
			current = current + "/" + part
		}

		// ディレクトリの存在確認（ChangeDir できるかで判定）
		if err := conn.ChangeDir(current); err != nil {
			log.Printf("[MKDIR] %s", current)
			if !dryRun {
				if mkErr := conn.MakeDir(current); mkErr != nil {
					return mkErr
				}
			}
		}
	}
	// ルートに戻しておく
	_ = conn.ChangeDir("/")
	return nil
}

func normalizeRemotePath(p string) string {
	cleaned := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned
}
