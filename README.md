# ESP32-P4 ハードウェア知識 MCP サーバー

ESP32-P4のHPコア向けPIE（Xespv2p2）とメディア周辺回路を、MCPのstdio経由で検索できます。データはEspressifのTRM v1.0の印字ページを参照します。

## 起動

[GitHub Releases](https://github.com/dj-oyu/esp32p4-hw-mcp/releases) の Linux ARM64バイナリ、または Go 1.25以降でビルドしたバイナリを使えます。命令表・レジスタ表はバイナリに内蔵されています。

```sh
go build -trimpath -o esp32p4-hw-mcp .
./esp32p4-hw-mcp --list
```

MCPクライアントは、stdioサーバーとしてバイナリの絶対パスを登録します。

```json
{
  "mcpServers": {
    "esp32p4-hw-mcp": {
      "command": "/absolute/path/to/esp32p4-hw-mcp"
    }
  }
}
```

## mcp-node-agent で常駐

[設定例](deploy/esp32p4-hw.json)をノードエージェントの conf.d に置きます。バイナリは設定の command に記載したパスへ配置します。TRMコーパスとP4 binutilsを使う場合は、env に ESP32P4_TRM_CORPUS と ESP32P4_TOOLCHAIN_BIN の絶対パスを指定します。Espressif crosstool-NG 16.1.0では、Xespv2p2用バックエンドの as-xespv2p2 と objdump-xespv2p2 を、それぞれ riscv32-esp-elf-as と riscv32-esp-elf-objdump の名前で配置する構成でも動作します。

## アイドル時のメモリ回収

ツール呼び出しやリソース取得が終わって30秒間操作がなければ、復元可能な命令・レジスタ索引とPDF本文のキャッシュを解放し、未使用のGoヒープを一度だけOSへ返します。MCPの接続は保持し、次の要求でデータを読み直します。Gatewayのpingやツール一覧取得はこの判定を延長しません。

環境変数 `ESP32P4_IDLE_AFTER` で間隔を変更できます（例 `1m`、`0` で無効化）。本文を頻繁に検索する常駐環境では、ページ単位で読める圧縮コーパスを利用できます。

## 検索と照合

| 調べたいこと | 呼び出し例 |
|---|---|
| PIEの構文・ビット配置・use/def段 | `get_instruction("ESP.VLD.128.IP")` |
| PIEのRAWストール見積もり | `analyze_sequence(["esp.vld.128.ip q0,a0,16", "esp.vadd.s16 q2,q0,q1"])` |
| P4アセンブラとの命令語照合 | `instruction_encoding("ESP.VADD.S16")` |
| メディア機能とTRMの参照箇所 | `get_media_block("PPA", "SRM")` |
| レジスタのオフセット、アクセス種別、バスアドレス | `get_register("PPA_SRM_COLOR_MODE_REG")` |
| ブロック単位のレジスタ一覧 | `list_registers(group="H264_DMA")` |

メディア系は **PPA、JPEG、H.264、ISP、LCD_CAM、MIPI CSI、MIPI DSI、VDMA、2D-DMA** の9ブロックを収録しています。CSI/DSIブリッジのベースは、固定リビジョンのESP-IDFヘッダーまで辿れます。レジスタ表のビットフィールドを確認するときは、応答の `detail_citation` からTRMの詳細ページを参照できます。

PIE命令の索引・メディア検索はバイナリ単体で動作します。TRM本文の `search_manual`、`get_page`、`get_instruction(..., include_manual_text=true)` を使う場合は、ローカルで生成したコーパスを `ESP32P4_TRM_CORPUS` に設定します。圧縮コーパスは問い合わせ時にページ単位で読み、本文全体を常駐させません。Popplerの `pdftotext` が使える場合は、代わりに固定版PDFのパスを `ESP32P4_TRM_PDF` に指定できます。PDFと全文コーパスは配布物に含まれません。[Espressifのハードウェア資料](https://docs.espressif.com/projects/esp-idf/en/v6.0/esp32p4/hw-reference/index.html)

`check_asm`、`instruction_encoding`、`decode_instruction` にはXespv2p2対応のEspressif RISC-V binutilsが必要です。ESP-IDFのツールをPATHに置くか、`ESP32P4_TOOLCHAIN_BIN` に `riscv32-esp-elf-as` と `riscv32-esp-elf-objdump` のあるディレクトリを指定してください。`toolchain_status` または `--paths` で実際にプローブしたバージョンとパスを確認できます。`check_asm` は命令とラベルを受け付けます。

`analyze_sequence` はTRM §4.6.1のRAW依存による直線コードの見積もりです。資源競合、分岐、メモリシステムの待ち時間は計算対象外です。TRM内で構文とスケジュールのオペランドが一致しない場合、該当箇所を未解決として返します。P4の実測ログは未同梱です。計測ログを設定すると `measured_timing` が実測値と有効性を返します。実機コスト較正とメディアアクセラレータの実測は未収録です。

## PIE 実機のサイクル計測

`experiments/pie-timing` はESP-IDF向けの計測アプリです。単一コア上のIRAMで、ロード・加算・乗算を生産側にした依存あり／なしの組を実行します。各サンプルは64組で、31回ずつ交互に測ります。ロード→加算（間隔1・2）、加算→加算（間隔1）の実測がTRMの予測と一致し、最小値が再現できることを有効性の条件にしています。

```powershell
idf.py -C experiments/pie-timing build
uv run --project . python -m esp32p4_hw_mcp.timing .\p4-timing-serial.log
```

既定のビルドはESP32-P4 rev. 3.x用です。ESP-IDFの早期シリコン用ビルドが必要な場合は、別のビルドディレクトリと未生成のsdkconfigを指定し、`-D "SDKCONFIG_DEFAULTS=sdkconfig.defaults;sdkconfig.defaults.early"` を追加してください。実機に書き込む前に、対象チップの実リビジョンと復元用バックアップを確認してください。

Brokerのシリアルログで `P4PIE BEGIN` から `P4PIE END` までを取得し、MCPサーバーの環境変数 `ESP32P4_TIMING_LOG` にパスを指定します。`measured_timing` は生サンプル、最小サイクル数、1組あたりの実測ストール、TRMの予測、判定とキャプチャのSHA-256を返します。ボードのCPU設定値は `cpu_hz`、カウンタの実測値は各ケースの `*_cycles` です。

## データの再生成と検証

```powershell
uv run --project . --extra corpus python tools/extract_trm.py <TRM-v1.0.pdf>
uv run --project . --extra corpus python tools/build_corpus.py <TRM-v1.0.pdf> p4-corpus.json.gz
uv run --project . python tools/audit_encodings.py
go test ./...
go build -o esp32p4-hw-mcp.exe .
$env:ESP32P4_MCP_TEST_BIN = (Resolve-Path ./esp32p4-hw-mcp.exe).Path
uv run --project . python tools/test_stdio.py
```

アセンブラ監査は各命令から代表のオペランド組を1つ生成し、TRMの確定ビットと照合します。`manual_errata` で監査の版・対象数と、TRMのペリフェラルアドレス表の矛盾を確認できます。

出所と公開条件は [NOTICE](NOTICE.md) を参照してください。
