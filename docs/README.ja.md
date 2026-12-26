# <img src="../internal/web/static/icons/logo.svg" alt="" width="36" align="absmiddle" /> Tunnel Manager

[English](../README.md) · [한국어](README.ko.md) · [中文](README.zh.md)

![Tunnel Manager: add three service ports and six Hosts, some behind others on a jump route of one or two hops, approve the host keys, give a service port to one more Host from its row, reach the service through the tunnel, add a local forward, see both in the status screen, switch off a jump host, and turn on a SOCKS5 proxy](demo.gif)

**Tunnel Manager は、サービスへの経路がないマシンからそのサービスを使えるようにします。**
そうしたマシンに SSH で接続し、それぞれにポートを 1 つ開かせて、そのポートへの接続を
SSH 接続を通してサービスまで転送します。直接届かないマシンへは、`ssh -J` のように、
ジャンプ経路に書かれたほかの Host を 1 段または何段か経由して接続します。あとはトンネルを
維持し続けます。切れたトンネルは再接続し、ブラウザの画面が、トンネルごとに今何をしているかを
示します。

実体はファイル 1 つです。データベースは自分で作る SQLite ファイル、設定はその中にあって
ブラウザから変更でき、UI と API はバイナリに組み込まれています。ほかにインストールするもの
はなく、最初の起動の前に用意しておく設定もありません。

**サービスポート: Host がポートを開きます。** サービスポートを担当する Host がそれぞれ
`local_port` を開き、そこに届いた接続を tunnel-manager が `service_address:service_port` へ運びます。

```mermaid
flowchart LR
    client(["Host に接続できるクライアント"])
    subgraph host ["Host - 登録した SSH サーバー"]
        port[["local_port<br/>SSH サーバーが開くポート"]]
    end
    subgraph here ["Tunnel Manager サーバー"]
        tm["tunnel-manager"]
    end
    service[("service_address:service_port<br/>tunnel-manager が接続できるアドレス")]

    tm ==>|"1. SSH で接続してポートを要求する"| port
    client -->|"2. local_port に接続する"| port
    port -->|"3. SSH 接続を通って"| tm
    tm -->|"4. サービスに接続する"| service
```

**ローカルフォワード: Tunnel Manager サーバーがポートを開きます。** 向きが逆で、`ssh -L` と同じです。
tunnel-manager がTunnel Manager サーバーに `local_port` を開き、そこへの接続を Host の SSH 接続を通して、
その Host が接続できるアドレス `target_address:target_port` へ運びます。

```mermaid
flowchart LR
    client(["Tunnel Manager サーバーに接続できるクライアント"])
    subgraph here ["Tunnel Manager サーバー"]
        port[["local_port<br/>tunnel-manager が開くポート"]]
        tm["tunnel-manager"]
    end
    subgraph host ["Host - 登録した SSH サーバー"]
        sshd["SSH サーバー"]
    end
    target[("target_address:target_port<br/>Host が接続できるアドレス")]

    tm ==>|"1. local_port を開いてから SSH で接続する"| sshd
    client -->|"2. local_port に接続する"| port
    port -->|"3. SSH 接続を通って"| sshd
    sshd -->|"4. 転送先に接続する"| target
```

Tunnel Manager サーバーの上で動くものは 3 つからできています。Host とサービスポートは自分で登録し、どの Host が
どのサービスポートを担当するかをチェックして、両者をつなぐ割り当てを作ります。トンネル 1 本は割り当て 1 つから
作られます。

| 構成要素 | 何か |
|----------|------|
| Host | 接続先の SSH サーバーです。アドレスかホスト名、ポート、ユーザー、そして秘密鍵かパスワードを登録します。直接届かないときは、ジャンプホストも登録します |
| サービスポート | 公開したいサービス (Tunnel Manager サーバーが接続できるアドレスなら、どこにあっても構いません) と、このサービスポートを担当する Host の上に開くポートです |
| 割り当て | どの Host がどのサービスポートを担当するかです。Host が有効で、それ自体もオンになっている割り当て 1 つが、トンネル 1 本です |
| ローカルフォワード | Tunnel Manager サーバーに開くポートです。届いた接続を 1 台の Host を経由して、その Host が届くアドレスへ送ります |

最後の行は任意で、上の 2 つ目の図がこれです。ローカルフォワードは作成した Host に属し、その Host の行の **Local forwards**
ボタンから追加します。

## 何が違うか

ポートフォワードは普通、一度設定したらそれきりです。`ssh -R`、`-L`、`-D` のコマンドを
フォワードごとに 1 つ、必要なら autossh や systemd ユニットで包んでおきます。Tunnel Manager は
フォワードを記録として保存し、記録のとおりに動かします。

- **サービスポートで組むリバーストンネル。** サービスは、Tunnel Manager サーバーから届くアドレスと、
  Host が代わりに開くポートとして一度だけ保存します。それを Host に割り当てると、Host ごとに
  そのポートを開き、届いた接続を `ssh -R` と同じようにサービスへ返します。1 つのサービスを
  複数の Host で公開し、1 つの Host が複数のサービスを運びますが、組み合わせごとにコマンドを
  置く必要はありません。
- **同じ Host でローカルフォワード。** `ssh -L` の向きも同じ方法で管理します。Tunnel Manager サーバーで
  開いたポートが Host を経由して、その Host だけが届くアドレスにつながります。その Host に
  属する記録として保存され、切れたらつなぎ直され、トンネルと同じステータス表に出ます。Host を
  `ssh -D` のように SOCKS5 プロキシとして使うこともできます。
- **ほかの Host の奥にある Host。** Host ごとにジャンプ経路、つまりその Host へ行くときに使う
  ジャンプホストを、`ssh -J` のように 8 台まで持てます。その Host のトンネル、ローカルフォワード、SOCKS5
  プロキシはすべてその経路を通り、途中で止まった接続はどの Host でなぜ止まったかを示します。
- **コマンドの寄せ集めではなく記録。** Host、サービスポート、割り当てはデータベースの行です。
  調整ループが動いているトンネルを保存されたものと同じに保ち、切れたトンネルは再接続します。
  続けて失敗するたびに待ち時間を倍にし、上限で止めます。1 つのステータス画面に、あるべき数、
  接続中の数、エラーの数が出ます。
- **開く範囲をフォワードごとに選び、実際にどこで開いたかを示します。** 割り当てとローカルフォワードごとに、
  ポートをすべてのインターフェースで開くかループバックだけで開くかを選びます。トンネルは、
  SSH サーバーが何と答えたかと Host で何が待ち受けているかをステータス画面に示します。どこに
  バインドするかを最終的に決めるのは SSH サーバーだからです (OpenSSH の `GatewayPorts`)。
  ローカルフォワードは Host が宛先に接続してみて、応答したかどうかをその Host のローカルフォワードに
  示します。SOCKS5 プロキシは、すべてのインターフェースを
  選ばない限りループバックで開きます。プロキシとローカルフォワードは、接続を受けるクライアントの
  アドレスをリストで制限できます。
- **アラート。** トンネル、ローカルフォワード、プロキシが設定した時間より長く切れたままなら
  Webhook かメールで知らせ、つながり直したらもう一度知らせます。
- **設定は 1 か所に。** 設定はデータベースにあり、ブラウザから変更します。設定一式を
  パスワードで封じた 1 つのファイルとして移せ、インポートするとそこにあったトンネル設定が
  ファイルの内容に置き換わります。SSH のパスワード、秘密鍵、Webhook と
  メールの設定は、Tunnel Manager サーバーのキーファイルで暗号化して保存します。
- **ほかに:** スコープを限った API トークン、`/api/metrics` の Prometheus メトリクス、
  `-install` で自分をサービスとしてインストールする単一バイナリ、13 の言語の画面。

## できること

- 割り当てごとにトンネルを確立し、監視し、接続が切れたら再接続します。
- ローカルフォワードも開きます。Tunnel Manager サーバーのポートが Host を経由して、その Host だけが届く
  アドレスへつながります。トンネルと同じように維持します。
- `ssh -D` と同じく Host を SOCKS5 プロキシにします。Tunnel Manager サーバーのポートをプロキシに設定した
  ブラウザは、その Host が届く先に届きます。接続は許可したアドレスからだけ受けます。
- Host へは、ジャンプ経路に書かれたほかの Host を何段でも経由して接続します。トンネル、
  ローカルフォワード、SOCKS5 プロキシがすべて同じ経路を通ります。
- トンネルが確立したら、転送ポートについて SSH サーバーが何と答えたかと、Host で何が待ち受けて
  いるかを伝えます。転送ポートをどのアドレスに開くかは SSH サーバー側が決めることだからです。
- UI と API を HTTPS で提供します。証明書は初回起動のときに自分で作り、独自の証明書を
  登録すればそちらを使います。
- SSH のパスワード、秘密鍵、証明書の秘密鍵を、Tunnel Manager サーバーのキーファイルで暗号化した
  まま保存します。
- 設定一式を暗号化して 1 つのファイルにまとめ、別の Tunnel Manager サーバーへ移行できます。インポートは
  そこの Host、サービスポート、ローカルフォワードをすべてファイルの内容に置き換え、置き換える前に
  何がいくつ削除され、いくつ入るかを示します。
- 設定画面で作ったトークンで、スクリプトから API を呼べます。トークンが届くのは作成時に選んだ
  スコープの範囲だけです。
- トンネルの状態を Prometheus メトリクスとして出し、Prometheus や telegraf が読み取りトークンで
  収集できます。
- トンネル、ローカルフォワード、SOCKS5 プロキシが設定した時間より長く切れたままなら、Webhook か
  メールで知らせ、つながり直したらもう一度知らせます。
- 画面を 13 の言語で表示します。ブラウザの隅で選ぶか、Tunnel Manager サーバーに設定しておきます。
  ログファイルは英語のままです。
- Linux、macOS、Windows でバイナリ 1 つとして動作します。C ライブラリも、別に動かす
  データベースサーバーも要りません。

## クイックスタート

[リリースページ](https://github.com/jollaman999/tunnel-manager/releases)から使っている
プラットフォーム向けのバイナリをダウンロードし、実行権限を付けて起動します。

```bash
chmod +x tunnel-manager-linux-amd64
./tunnel-manager-linux-amd64
```

**macOS では隔離属性も外します。** ブラウザでダウンロードしたファイルには
`com.apple.quarantine` が付き、macOS はこの属性が付いたまま Apple の公証を受けていないバイナリを
起動しません。Apple シリコンなら `darwin-arm64`、Intel Mac なら `darwin-amd64` のバイナリを使います。

```bash
chmod +x tunnel-manager-darwin-arm64
xattr -d com.apple.quarantine tunnel-manager-darwin-arm64
./tunnel-manager-darwin-arm64
```

`curl` で取ってきたファイルにはこの属性が付きません。そのとき `xattr` は `No such xattr` と
答えますが、無視してかまいません。

Windows では実行権限を付ける必要はありません。PowerShell から起動します。

```powershell
.\tunnel-manager-windows-amd64.exe
```

初回起動でデータベースとアカウントと証明書が作られ、そのアカウントのパスワードがどこにある
かがログに出ます。

```text
created the account with an initial password. Read the password from the file, log in with it,
and set a username and a password. The file is written with permission 0600 and holds the only
copy of the password  {"log_id": "account.created_with_initial_password",
"initial_password_file": "<dir>/initial-password"}
```

そのファイルがプラットフォームごとにどこにあり、どう読むかは[初期パスワードの確認](#初期パスワードの確認)にあります。

ブラウザで `https://127.0.0.1:8888/` を開きます。証明書はTunnel Manager サーバーが自分自身に向けて
署名したものなので、ブラウザは警告を出します。その警告と照合する指紋は、起動ログと設定
画面にあります。

**ユーザー名は空のまま**、さきほどのファイルにあるパスワードでログインし、アカウントがこの先
使うユーザー名とパスワードを決めます。初期設定が終わると、そのファイルは削除されます。あとは
Host とサービスポートを、それぞれの画面から追加します。どのトンネルが何をしているかは状態
画面で分かります。

データベースは `-db` でファイルを指定しない限り、プラットフォームのユーザーデータ
ディレクトリの下に置かれます。Docker Compose、systemd ユニット、ソースからのビルドは
下のリファレンスにあります。

## サービスとしてインストール

`-install` は、このプログラムをその機械のサービスにします。実行ファイルを所定の場所に置き、
データディレクトリを作り、systemd か launchd か Windows のサービス制御マネージャーに
サービスを登録して起動します。以後は起動時に立ち上がり、落ちても自分で立ち上がり直します。

```bash
sudo ./tunnel-manager-linux-amd64 -install
```

Windows では、**管理者として実行**で開いた PowerShell かコマンドプロンプトから同じコマンドを実行します。

```powershell
.\tunnel-manager-windows-amd64.exe -install
```

| プラットフォーム | 実行ファイル | データ |
|------------------|--------------|--------|
| Linux | `/usr/local/bin/tunnel-manager` | `/var/lib/tunnel-manager/` |
| macOS | `/usr/local/bin/tunnel-manager` | `/Library/Application Support/tunnel-manager/` |
| Windows | `C:\Program Files\tunnel-manager\tunnel-manager.exe` | `C:\ProgramData\tunnel-manager\` |

**インストールされるバイナリは最新リリースです。** GitHub からダウンロードし、そのリリースの
`SHA256SUMS` に対する署名(`SHA256SUMS.sig`)をプログラムが持つリリース公開鍵で確認したうえで、
ダウンロードしたファイルをそのチェックサムと照合します。`SHA256SUMS` の最初の行
`# tunnel-manager vX.Y.Z` も一緒に署名されていて、リリースのタグと同じバージョンでなければ
なりません。署名かバージョンの行かチェックサムが合わなければインストールを止めます。リリースに
接続できなくても、署名を始める前に作られたリリースでも、バージョンの行が無い v5.0.0 までの
リリースでも、いま実行したファイルより古いリリースでも、失敗にはなりません。そのときは、いま実行したファイルを代わりにインストールし、どちらが
インストールされたかを報告に出します。

`sudo tunnel-manager -uninstall` で元に戻します。サービスを止め、登録を外し、インストールした
実行ファイルを削除します。**データは残します。** どこに残したかは報告に出ます。データ
ディレクトリごと削除するには `-purge` を付けますが、`-purge` が削除したものは元に戻せません。

## 初期パスワードの確認

`initial-password` ファイルは、データベースファイルのあるディレクトリに書かれます。それがどの
ディレクトリかは Tunnel Manager サーバーをどう起動したかで決まり、コマンドラインで `-db` を
指定すると、そのデータベースファイルの隣に書かれます。

| 起動のしかた | ファイル | 読むコマンド |
|--------------|----------|--------------|
| Linux、直接起動 | `~/.config/tunnel-manager/initial-password` | `cat ~/.config/tunnel-manager/initial-password` |
| macOS、直接起動 | `~/Library/Application Support/tunnel-manager/initial-password` | `cat ~/Library/Application\ Support/tunnel-manager/initial-password` |
| Windows、直接起動 | `%AppData%\tunnel-manager\initial-password` | `Get-Content "$env:APPDATA\tunnel-manager\initial-password"` |
| Linux、`-install` | `/var/lib/tunnel-manager/initial-password` | `sudo cat /var/lib/tunnel-manager/initial-password` |
| macOS、`-install` | `/Library/Application Support/tunnel-manager/initial-password` | `sudo cat '/Library/Application Support/tunnel-manager/initial-password'` |
| Windows、`-install` | `C:\ProgramData\tunnel-manager\initial-password` | **管理者として実行**で開いた PowerShell で `Get-Content C:\ProgramData\tunnel-manager\initial-password` |
| Docker Compose | `./_data/initial-password` | `docker compose exec tunnel-manager cat /data/initial-password` |

Linux で `$XDG_CONFIG_HOME` が設定されていれば、`~/.config/tunnel-manager/` の代わりに
`$XDG_CONFIG_HOME/tunnel-manager/` に書かれます。

**サービスとしてインストールすると、このファイルは root しか読めません。** サービスは `root`
(Windows では `LocalSystem`)で動き、データディレクトリはパーミッション `0700` で作られるので、
一般アカウントからそのディレクトリに `cd` したり `cat` したりすると `Permission denied` になります。
`sudo cat` なら root のシェルに切り替えなくても読めます。
Windows では、このファイルを読めるのは所有者と SYSTEM と Administrators だけです。

## さらに読むなら

[reference.ja.md](reference.ja.md) がすべてです。

| 節 | 何が書いてあるか |
|----|------------------|
| [動作の仕組み](reference.ja.md#動作の仕組み) | 調整ループ、割り当て、トンネル 1 本の最初から最後まで、ローカルフォワード、Host の SOCKS5 プロキシ、ジャンプ経路 |
| [インストールと起動](reference.ja.md#インストールと起動) | フラグ、ファイルの置き場所、Docker Compose、systemd、ソースから |
| [サービスとしてインストールする](reference.ja.md#サービスとしてインストールする) | 4 つのフラグ、すでにインストールされているときの動き、アンインストールがパスをどこから読むか |
| [HTTPS と証明書](reference.ja.md#https-と証明書) | ブラウザの警告、独自の証明書の登録、更新、HTTPS の無効化 |
| [初回起動とアカウント](reference.ja.md#初回起動とアカウント) | 初期パスワード、初期設定、認証情報の変更 |
| [内蔵 UI](reference.ja.md#内蔵-ui) | それぞれの画面が何を見せ、何ができるか、そしてどの言語で表示できるか |
| [設定](reference.ja.md#設定) | すべての設定項目、いつ有効になるか、アラート、サーバーが起動しなくなったときの復旧手順 |
| [API エンドポイント](reference.ja.md#api-エンドポイント) | すべての呼び出しと、スクリプトに要るログインと CSRF トークン |
| [トンネルの状態を読む](reference.ja.md#トンネルの状態を読む) | 4 つの数、状態が意味するもの、転送ポートがどこに開くか |
| [暗号化キー](reference.ja.md#暗号化キー) | 暗号化キーが何を暗号化するか、失うと何が起きるか |
| [非 root ユーザーで動かす](reference.ja.md#非-root-ユーザーで動かす) | ファイルディスクリプタの上限、ポート、ファイルの所有権 |

UI の中のマニュアルは、そのファイルの前半と同じことを書いています。マニュアルは独立した
タブで、まだログインできない人のために、ログイン画面からもパネルとして開けるようになっています。

## ライセンス

Copyright 2025-2026 jollaman999。Apache License 2.0。[LICENSE](../LICENSE) を参照してください。
