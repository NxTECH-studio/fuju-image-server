# 認証付き画像ストレージ (Authenticated Image Storage)

## 概要

S3/R2 ライクな自前オブジェクトストレージを Go で構築する。SNS のアイコン・投稿画像を、署名付き URL によるアップロード／取得で扱い、サーバー側で形式・サイズ変換と検証を行う。
将来 S3 / Cloudflare R2 への置換が可能になるよう、API・データモデル・内部抽象を S3 互換に寄せて設計する。

## 背景・目的

- SNS で必要となるアイコン・投稿画像を保管する基盤を、外部の S3/R2 に依存せず自前で運用したい。
- アップロード／ダウンロードはどちらも Pre-signed URL を介し、URL 自体に有効期限・スコープが乗ることでクライアント直結のセキュアな入出力を実現する。
- 画像は用途別に決まったサイズ／形式に揃えてから保存することで、配信側の負荷を抑え、フロントの実装も単純化する。
- 将来的に S3 / R2 へ置換できるよう、最初から **互換性のある抽象** で設計する（後出しでは破壊的変更が増えるため）。

## ゴール (Must)

- ユーザーが署名付き URL で画像を直接アップロードできる。
- ユーザーが署名付き URL で画像を直接取得できる。
- 投稿画像は **アップロード時** にサーバー側で規定サイズへ変換して保存する。
- アイコンは **クライアント側でクリップ（リサイズ／切り抜き）** された状態で送られてくる前提で、サーバーは仕様（サイズ・形式・容量）を **検証** し、合致しなければエラーを返す。
- 画像形式は WebP / AVIF をサポート。
- **OpenAPI (Swagger) を Single Source of Truth とし、Go の型・ハンドラ I/F を自動生成する。**
- **シーケンス図・ER 図を Mermaid で `docs/` に置き、設計の正本として保守する。**

## 設計の柱

### 1. OpenAPI を正とする (Spec-First)

- `api/openapi.yaml` を仕様の **正本** とする。
- `oapi-codegen` で `internal/api/gen/` に **型** と **サーバーインターフェース** を生成する。
  - ハンドラ実装は生成された interface を満たす形で書き、I/F が変わると **コンパイルエラー** で気づける。
- CI で次を実行し、ドリフトを禁止する:
  - `oapi-codegen` 再生成 → `git diff --exit-code`（生成物がコミット差分と一致）
  - `redocly lint` または `vacuum` で OpenAPI Lint
  - クライアント TS 型 (`openapi-typescript`) も合わせて生成し、サービスサーバー側に配布できるようにする (任意)
- リクエスト／レスポンスのバリデーションも生成スキーマ駆動 (`kin-openapi` の Validator など) で行う。

### 2. S3/R2 互換を意識した設計

将来の置換コストを下げるために、以下のレイヤを **S3 互換に寄せて** 設計する。
（フル S3 API 互換を提供するのではなく、内部で「S3 SDK にそのまま差し替え可能」な粒度で抽象する）

- **オブジェクトモデル**:
  - `bucket` / `key` / `etag (sha256)` / `content_type` / `content_length` / `last_modified` / `metadata (map)` を一級属性として持つ。
  - `kind` (icon, post:thumb 等) は **bucket か key prefix にマップ**（後述）。
- **キー設計**:
  - `s3://<bucket>/<owner>/<kind>/<id>[/<variant>].<ext>`
  - 例: `images/u_123/post/01HX.../large.webp`
  - 区切り `/` を尊重し、S3 と同じ意味論で扱う（リスト時の prefix・delimiter）。
- **ストレージ抽象 `storage.Backend`** （メソッドは S3 SDK と命名・引数を揃える）:
  - `PutObject(ctx, bucket, key, body, opts) (PutObjectOutput, error)`
  - `GetObject(ctx, bucket, key, opts) (GetObjectOutput, error)`  // io.ReadCloser を返す
  - `HeadObject(ctx, bucket, key) (HeadObjectOutput, error)`
  - `DeleteObject(ctx, bucket, key) error`
  - `ListObjectsV2(ctx, bucket, prefix, continuationToken, maxKeys) (ListObjectsV2Output, error)`
  - 実装: `LocalFSBackend`（PoC）／将来 `S3Backend`（aws-sdk-go-v2）／`R2Backend`（同 SDK + R2 endpoint）。
- **Pre-signed URL の互換戦略**:
  - 内部の Pre-signed URL は HMAC-SHA256 ベースの独自方式とする（S3 SigV4 完全互換は実装コストが高い）。
  - ただし **「ユーザー → 署名付き URL に対し PUT/GET する」フロー自体は同じ** にしておき、置換時は presign 発行ロジックだけを差し替える（aws-sdk-go-v2 の `PresignClient` を使う）。
  - クエリパラメータ名は S3 と衝突しないようプレフィックス `x-img-` を付ける (`x-img-sig`, `x-img-exp`, `x-img-kind`, `x-img-owner`)。これにより S3 SigV4 (`X-Amz-*`) と将来併用しやすい。
- **メタデータ**:
  - DB の `objects` テーブルに上記 S3 互換属性を持たせる。`metadata` は `JSONB`。
  - DB を権威にし、ストレージ層は冪等な書き込み先として扱う（S3/R2 でも同じ運用にできる）。

### 3. ドキュメントとしての Mermaid 図

- `docs/diagrams/sequence-upload.mmd` … アップロード（presign → PUT → 変換 → 保存）
- `docs/diagrams/sequence-download.mmd` … ダウンロード（presign → GET）
- `docs/diagrams/sequence-token.mmd` … client credentials → アクセストークン発行
- `docs/diagrams/er.mmd` … メタデータ ER 図
- README から相対参照。GitHub 上で自動レンダリングされるため `.mmd` をそのまま読めるが、CI で `mermaid-cli` により `.svg` も生成して配布物に含める（任意）。

## 影響範囲

新規プロジェクトのため既存ファイルへの影響なし。以下を新設する:

```
api/
  openapi.yaml              … OpenAPI 3.1 仕様（正本）
cmd/
  api/main.go               … HTTP サーバー起動
internal/
  api/
    gen/                    … oapi-codegen の生成物（手で編集しない）
    server.go               … 生成 interface を満たすハンドラ実装
  auth/                     … client credentials 検証 / アクセストークン発行・検証
  signer/                   … Pre-signed URL 発行・検証 (HMAC)
  storage/
    backend.go              … S3 互換 interface 定義
    localfs.go              … ローカルディスク実装
    s3.go                   … 将来用スタブ（aws-sdk-go-v2）
  image/                    … デコード / リサイズ / 形式変換 / 検証
  metadata/                 … RDB アクセス (objects テーブル)
  config/                   … 環境変数 / プロファイル読み込み
configs/
  sizes.icon.yaml           … アイコン許容サイズ・形式・容量
  sizes.post.yaml           … 投稿画像の生成サイズ (例: thumb/medium/large)
migrations/                 … スキーマ
docs/
  diagrams/
    sequence-upload.mmd
    sequence-download.mmd
    sequence-token.mmd
    er.mmd
  tasks/                    … 本ドキュメント
tools/
  oapi-codegen.yaml         … 生成設定
.github/workflows/ci.yaml   … OpenAPI ドリフト検査・lint・test
Makefile                    … gen / lint / test / run
```

破壊的変更: なし（新規）。

## アーキテクチャ概要

ユーザーは本サーバーへ直接認証せず、サービスサーバー（クライアントアプリのバックエンド）が
client_id + client_secret で本サーバーから Pre-signed URL を取得してユーザーへ受け渡す。
ユーザーはその署名付き URL を使って **本サーバーのアップロード／ダウンロードエンドポイントへ直接 PUT/GET** する。

```
[End User] ─(1)─▶ [Service Server] ─(2: client_id+secret)─▶ [Image Server: presign]
                       ◀─(3: presigned URL)──────────────────
[End User] ◀─(4: presigned URL)─ [Service Server]
   │
   │ (5) PUT  <presigned upload URL>   …本体
   ▼
[Image Server: Upload Endpoint] ── 署名検証 → 用途別仕様で 検証/変換 → メタDB → ストレージ書込

[End User] ─(6)─▶ [Image Server: Download Endpoint]  (presigned download URL)
                  └─ 署名検証 → メタDB参照 → ストレージから配信
```

### シーケンス図 (Mermaid)

#### Token 発行 (`docs/diagrams/sequence-token.mmd`)

```mermaid
sequenceDiagram
    autonumber
    participant SS as Service Server
    participant IMG as Image Server
    SS->>IMG: POST /v1/oauth/token (Basic client_id:secret)
    IMG->>IMG: Argon2id で secret_hash を照合
    alt OK
      IMG-->>SS: 200 {access_token, expires_in}
    else NG
      IMG-->>SS: 401 invalid_client
    end
```

#### アップロード (`docs/diagrams/sequence-upload.mmd`)

```mermaid
sequenceDiagram
    autonumber
    participant U as End User
    participant SS as Service Server
    participant IMG as Image Server
    participant ST as Storage Backend
    participant DB as Metadata DB

    U->>SS: 画像アップロード要求 (kind, owner)
    SS->>IMG: POST /v1/uploads/presign (access_token, kind, owner)
    IMG->>IMG: クライアント検証 + 署名生成
    IMG-->>SS: 200 {url, headers, expires_at, object_key}
    SS-->>U: presigned URL 受け渡し

    U->>IMG: PUT {presigned URL} (画像本体)
    IMG->>IMG: 署名検証 (kind/owner/exp)
    alt kind=icon (検証のみ)
      IMG->>IMG: プロファイル検証 (寸法/形式/容量/アスペクト)
      alt 違反
        IMG-->>U: 400 Bad Request
      end
    else kind=post (生成)
      IMG->>IMG: variants 生成 (thumb/medium/large, WebP)
    end
    IMG->>DB: INSERT objects(...) [トランザクション開始]
    IMG->>ST: PutObject(bucket, key, body)
    IMG->>DB: COMMIT
    IMG-->>U: 201 {object_key, variants}
```

#### ダウンロード (`docs/diagrams/sequence-download.mmd`)

```mermaid
sequenceDiagram
    autonumber
    participant U as End User
    participant SS as Service Server
    participant IMG as Image Server
    participant ST as Storage Backend
    participant DB as Metadata DB

    U->>SS: 画像取得 URL を要求 (object_key)
    SS->>IMG: POST /v1/downloads/presign (access_token, object_key)
    IMG->>DB: HeadObject 相当の存在確認
    IMG-->>SS: 200 {url, expires_at}
    SS-->>U: presigned URL

    U->>IMG: GET {presigned URL}
    IMG->>IMG: 署名検証
    IMG->>ST: GetObject(bucket, key)
    ST-->>IMG: stream
    IMG-->>U: 200 (Content-Type, Cache-Control)
```

### ER 図 (`docs/diagrams/er.mmd`)

```mermaid
erDiagram
    OAUTH_CLIENTS ||--o{ OBJECTS : owns
    OBJECTS ||--o{ OBJECT_VARIANTS : has

    OAUTH_CLIENTS {
        uuid    id PK
        string  client_id UK
        string  client_secret_hash
        string  name
        timestamptz created_at
        timestamptz revoked_at
    }

    OBJECTS {
        uuid     id PK
        string   bucket
        string   key UK "S3 互換キー"
        string   owner_id "サービスサーバー側ユーザー ID"
        string   kind "icon | post"
        string   content_type
        bigint   content_length
        string   etag "sha256 hex"
        jsonb    metadata
        timestamptz created_at
        timestamptz last_modified
    }

    OBJECT_VARIANTS {
        uuid     id PK
        uuid     object_id FK
        string   variant "thumb | medium | large | original"
        string   key UK
        int      width
        int      height
        bigint   content_length
        string   format "webp | avif"
    }
```

## API 仕様（OpenAPI で正本化）

`api/openapi.yaml` で次を定義する。コードはここから生成する。

### サービスサーバー → 本サーバー（client credentials 認証）

| Method | Path | 認証 | 用途 |
|---|---|---|---|
| POST | `/v1/oauth/token` | client_id + client_secret (Basic) | アクセストークン発行（短命） |
| POST | `/v1/uploads/presign` | アクセストークン (Bearer) | アップロード用の署名付き URL を発行（`owner_id`, `kind`） |
| POST | `/v1/downloads/presign` | アクセストークン (Bearer) | 取得用の署名付き URL を発行（`object_key` または `kind+id`） |
| GET  | `/v1/objects/{key}` (内部用) | アクセストークン | メタデータ参照 (HeadObject 相当) |

### エンドユーザー → 本サーバー（署名付き URL）

| Method | Path | 認証 | 用途 |
|---|---|---|---|
| PUT | `/v1/objects/{bucket}/{key+}?x-img-sig=...&x-img-exp=...&x-img-owner=...&x-img-kind=...` | 署名検証 | 画像本体のアップロード受信 |
| GET | `/v1/objects/{bucket}/{key+}?x-img-sig=...&x-img-exp=...&x-img-owner=...` | 署名検証 | 画像配信 |

`{key+}` は S3 同様 `/` を含むパス。

### 署名方式

- アルゴリズム: `HMAC-SHA256(secret, method + "\n" + bucket + "\n" + key + "\n" + exp + "\n" + kind + "\n" + owner_id)`
- クエリ: `x-img-sig`, `x-img-exp`, `x-img-kind`, `x-img-owner`（S3 SigV4 と衝突しない命名）
- 検証は `crypto/hmac.Equal` で定数時間比較。

## 実装ステップ

1. **プロジェクト初期化**
   - `go mod init github.com/<owner>/image`、ディレクトリ雛形、`Makefile`（`gen`, `lint`, `test`, `run`）。

2. **OpenAPI 正本 + 自動生成パイプライン**
   - `api/openapi.yaml` 初版（上記エンドポイント・スキーマ）。
   - `tools/oapi-codegen.yaml` で server / types を生成。
   - `make gen` を CI で実行し、生成物コミットとの差分が無いことを保証。

3. **設定ローダー**
   - 環境変数 (`PORT`, `DB_DSN`, `STORAGE_DRIVER` (`localfs`|`s3`), `STORAGE_ROOT`, `STORAGE_BUCKET`, `SIGNING_SECRET`, `OAUTH_CLIENTS`)。
   - `OAUTH_CLIENTS` は `client_id:client_secret_argon2_hash` の列挙、または DB テーブル参照。
   - `configs/sizes.icon.yaml` / `configs/sizes.post.yaml` のスキーマと読み込み。

4. **ストレージ抽象 (S3 互換)**
   - `storage.Backend` interface（メソッド名・I/O 型を S3 SDK に寄せる）。
   - `LocalFSBackend` 実装（`STORAGE_ROOT/<bucket>/<key>` に書き、メタは別ファイル `.meta.json` を持たない設計＝メタは DB 一本化）。
   - `S3Backend` のシグネチャだけ用意し、ビルドできる空実装でコミット（後続タスクで本実装）。

5. **メタデータ層 (RDB / PostgreSQL 第一候補)**
   - スキーマ: `oauth_clients`, `objects`, `object_variants`（ER 図参照）。
   - マイグレーション (`golang-migrate`)。

6. **署名 (signer)**
   - 発行 / 検証関数。`exp` チェック、`bucket`/`key`/`kind`/`owner` バインド、定数時間比較。

7. **認証ミドルウェア (client credentials)**
   - `POST /v1/oauth/token` で client_id+secret を Basic 受領 → Argon2id 照合 → 短命 JWT 発行。
   - `presign` 系は Bearer access_token を要求。
   - レート制限・失敗カウンタは初期実装ではログのみ。

8. **画像処理 (image)**
   - デコード: 入力 WebP/AVIF（必要に応じて JPEG/PNG）。
   - 検証 (アイコン): プロファイル違反は 400。
   - 変換 (投稿): プロファイルの各バリアントを生成し、出力形式に統一。
   - ライブラリ選定: `disintegration/imaging` + WebP/AVIF エンコーダ。CGo 採用可否は別途決定。

9. **ハンドラ実装 (生成 interface 充足)**
   - `POST /v1/oauth/token`
   - `POST /v1/uploads/presign` / `POST /v1/downloads/presign`
   - `PUT /v1/objects/{bucket}/{key+}` / `GET /v1/objects/{bucket}/{key+}`
   - DB → Storage の順序、トランザクション境界、失敗時のロールバック（ストレージ書込済み孤児はクリーンアップ Job で回収する想定）。

10. **テスト**
    - signer の境界値（期限切れ・改ざん・パラメータ差し替え）。
    - アイコン検証の合格／不合格ケース。
    - 投稿変換のサイズ／形式が仕様通りか。
    - presign → upload → download の E2E (`httptest`)。
    - **OpenAPI 適合性テスト**: 各レスポンスを生成スキーマに対してバリデーション。

11. **ドキュメント**
    - `README.md` に起動手順・環境変数・OpenAPI / Mermaid 図への導線。
    - `docs/diagrams/*.mmd` を保守する。

## テスト要件

- 署名検証: 改ざんされた `x-img-sig`、期限切れ `x-img-exp`、`kind`/`owner`/`bucket`/`key` の不一致をすべて 401/403 で拒否。
- アイコン: プロファイル違反（サイズ／形式／容量／アスペクト）が 400 で拒否される。
- 投稿: アップロード後、各バリアントが規定サイズ以下・指定形式で保存されている。
- メタデータ: ストレージに存在しないオブジェクトの GET は 404。
- 認証: 不正な `client_id` / `client_secret` の `oauth/token` 要求が 401。失効した access_token での presign は 401。
- 認可境界: presign で発行された URL の `owner` / `kind` を改ざんすると署名不一致で拒否される。
- **OpenAPI ドリフト**: `make gen` 実行差分なし。`redocly lint` パス。
- **将来差し替え可能性**: `LocalFSBackend` / `S3Backend` 双方が `storage.Backend` を満たすコンパイル確認。

## 技術的な補足・要決定事項

- **スケール戦略の保留点**: 「完全自前実装」と「スケール前提」は両立に工夫が要る。本タスクはまず以下で進め、データ層の水平分割は次タスクに切り出す:
  - API ノードはステートレス（複数台前提）。
  - ストレージは `storage.Backend` 抽象で、初期実装は単一ディスク／共有ディスクどちらにも差し替え可能。
  - 将来選択肢: (a) オブジェクトキーの一貫性ハッシュで自前シャーディング、(b) 共有ストレージ (NFS 等)、(c) MinIO へ差し替え、(d) S3/R2 へ移行。
- **アップロードの転送経路**: エンドユーザーは Pre-signed URL を使って **本サーバーのアップロードエンドポイントに直接 PUT**。サービスサーバーは画像本体を中継しない（presign 発行のみ）。変換／検証は本サーバー側で同期に実行する。
- **DB**: 第一候補 PostgreSQL（要確認）。
- **AVIF エンコード**: 純 Go 実装は限定的。CGo 採用可否を要確認。
- **CDN／キャッシュ**: 取得経路の `Cache-Control` / 署名済み URL の TTL 戦略は本タスク外。
- **ウイルススキャン・EXIF 除去**: 本タスク外（後続）。
- **S3 完全互換**: 本サーバー自体が S3 API（SigV4 / XML レスポンス）を提供することは目標としない。あくまで「S3/R2 へ置き換え可能な抽象を持つ」のがゴール。

## オープンクエスチョン

1. ストレージのスケール方針: 自前シャーディング実装 / 共有ディスク / 既存OSS (MinIO) のうちどれを最初に置くか？
2. RDB は PostgreSQL で良いか？
3. AVIF サポートで CGo を許容するか？
4. サービスサーバーは複数想定か（マルチテナント）／単一サービス前提か？クライアント登録の管理方法（env 列挙 / DB テーブル）。
5. OpenAPI のリンタ・コードジェネレータは `oapi-codegen` + `redocly lint` で良いか（候補: `ogen`, `vacuum`）？
