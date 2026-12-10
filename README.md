# ftp-mirror

* ローカルPCのディレクトリをFTPサーバーにミラーリングコピーする
* Windowsコマンドラインツール
* Go言語製

## 使用方法

```bat
Usage: ftp-mirror [options]
options:
  -host ホスト名:ポート番号
  -user ユーザー名
  -pass パスワード
  -local ローカルフォルダ
  -remote リモートフォルダ
  -ignore .gitignoreのパス // default=./.gitignore
  -tls {none | explicit | implicit} // default=none
  -insecure {true | false} // default=false
  -dry-run {true | false} // default=false
```

## 機能

* タイムスタンプを見て、ローカルのほうが新しいファイルのみコピーする
* リモートのみに存在するファイルはリモートから削除する
* ローカルファイルの改行コードがCR+LFならすべてLFに変換してコピーする
* FTPサーバーはMDTMとMFMT（タイムスタンプ取得や設定）コマンド必須
* .gitignoreで除外ファイルが指定できる


## 開発環境・ツール

* Windows11
* go.exe // [Go言語公式](https://go.dev/)
* make.exe // [GnuWin32](https://gnuwin32.sourceforge.net/)
* rm.exe // [Git for Windows](https://gitforwindows.org/)
* cp.exe // [Git for Windows](https://gitforwindows.org/)

## ライセンスと免責事項

* 本プログラムは著作権フリー（パブリック・ドメイン）です。
* 商用・非商用問わず、複製・改変・再配布など自由です。クレジット表記も不要です。
* 本プログラム使用によって生じたトラブルや損害等について、作者は一切の責任を負いません。
