CREATE TABLE achievement_defs (
	appid BIGINT NOT NULL, 
	image_name VARCHAR(160) NOT NULL, 
	apiname VARCHAR(160), 
	name VARCHAR(400), 
	description VARCHAR(800), 
	icon_url VARCHAR(500), 
	icon_gray_url VARCHAR(500), 
	global_percent FLOAT, 
	display_order INTEGER NOT NULL, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (appid, image_name)
);

CREATE TABLE achievement_games (
	steamid VARCHAR(20) NOT NULL, 
	appid BIGINT NOT NULL, 
	name VARCHAR(400), 
	playtime_min INTEGER NOT NULL, 
	last_played BIGINT NOT NULL, 
	total_achievements INTEGER NOT NULL, 
	unlocked INTEGER NOT NULL, 
	source VARCHAR(12) NOT NULL, 
	schema_synced_at DATETIME, 
	state_synced_at DATETIME, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (steamid, appid)
);

CREATE TABLE achievement_notes (
	steamid VARCHAR(20) NOT NULL,
	appid BIGINT NOT NULL,
	image_name VARCHAR(160) NOT NULL,
	content VARCHAR(140) NOT NULL,
	mood VARCHAR(12),
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (steamid, appid, image_name)
);

CREATE TABLE achievement_states (
	steamid VARCHAR(20) NOT NULL, 
	appid BIGINT NOT NULL, 
	image_name VARCHAR(160) NOT NULL, 
	achieved BOOLEAN NOT NULL, 
	unlock_time BIGINT NOT NULL, 
	synced_at DATETIME NOT NULL, 
	PRIMARY KEY (steamid, appid, image_name)
);

CREATE TABLE agent_events (
	id INTEGER NOT NULL, 
	run_id VARCHAR(32) NOT NULL, 
	seq INTEGER NOT NULL, 
	event_type VARCHAR(32) NOT NULL, 
	payload JSON, 
	created_at DATETIME, 
	PRIMARY KEY (id), 
	CONSTRAINT ux_agent_event_run_seq UNIQUE (run_id, seq), 
	FOREIGN KEY(run_id) REFERENCES agent_runs (id) ON DELETE CASCADE
);

CREATE TABLE agent_memories (
	id VARCHAR(32) NOT NULL, 
	category VARCHAR(32) NOT NULL, 
	"key" VARCHAR(64) NOT NULL, 
	value JSON NOT NULL, 
	confidence FLOAT NOT NULL, 
	source VARCHAR(64), 
	created_at DATETIME, 
	updated_at DATETIME, 
	PRIMARY KEY (id), 
	CONSTRAINT ux_agent_memory_category_key UNIQUE (category, "key")
);

CREATE TABLE agent_runs (
	id VARCHAR(32) NOT NULL, 
	session_id VARCHAR(32) NOT NULL, 
	runner VARCHAR(16) NOT NULL, 
	"trigger" VARCHAR(16) NOT NULL, 
	meta JSON, 
	status VARCHAR(24) NOT NULL, 
	error_code VARCHAR(64), 
	created_at DATETIME, 
	started_at DATETIME, 
	finished_at DATETIME, 
	PRIMARY KEY (id), 
	FOREIGN KEY(session_id) REFERENCES agent_sessions (id) ON DELETE CASCADE
);

CREATE TABLE agent_sessions (
	id VARCHAR(32) NOT NULL, 
	created_at DATETIME, 
	updated_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE alert_events (
	id INTEGER NOT NULL, 
	alert_id INTEGER NOT NULL, 
	appid BIGINT NOT NULL, 
	region VARCHAR(10) NOT NULL, 
	price BIGINT, 
	price_cny BIGINT, 
	triggered_at DATETIME, 
	notified BOOLEAN NOT NULL, 
	details_json JSON, 
	PRIMARY KEY (id)
);

CREATE TABLE app_settings (
	"key" VARCHAR(64) NOT NULL, 
	value_json JSON, 
	updated_at DATETIME, 
	PRIMARY KEY ("key")
);

CREATE TABLE bill_cdk_games (
	id INTEGER NOT NULL, 
	import_id INTEGER NOT NULL, 
	name VARCHAR(300) NOT NULL, 
	appid BIGINT, 
	date VARCHAR(20) NOT NULL, 
	acq VARCHAR(10) NOT NULL, 
	acq_label VARCHAR(40) NOT NULL, 
	manual_fen BIGINT, 
	PRIMARY KEY (id)
);

CREATE TABLE bill_game_txs (
	id INTEGER NOT NULL, 
	import_id INTEGER NOT NULL, 
	date VARCHAR(20) NOT NULL, 
	tx_type VARCHAR(20) NOT NULL, 
	items_json TEXT NOT NULL, 
	currency VARCHAR(10) NOT NULL, 
	amount FLOAT NOT NULL, 
	sign INTEGER NOT NULL, 
	cny_fen BIGINT, 
	fx_rate FLOAT, 
	fx_note VARCHAR(60) NOT NULL, 
	payment VARCHAR(120) NOT NULL, 
	discount_pct VARCHAR(20) NOT NULL, 
	orig_price FLOAT, 
	wallet_balance VARCHAR(60) NOT NULL, 
	base_price VARCHAR(60) NOT NULL, 
	payment_parts_json TEXT, 
	gift_to_json TEXT, 
	is_gift BOOLEAN NOT NULL, 
	is_refund BOOLEAN NOT NULL, 
	orig_is_gift BOOLEAN NOT NULL, 
	raw_idx INTEGER NOT NULL, 
	PRIMARY KEY (id)
);

CREATE TABLE bill_imports (
	id INTEGER NOT NULL, 
	steam_id VARCHAR(20), 
	nickname VARCHAR(120) NOT NULL, 
	avatar_base64 TEXT NOT NULL, 
	source_file VARCHAR(300) NOT NULL, 
	imported_at DATETIME, 
	warnings_json TEXT NOT NULL, 
	market_json TEXT,
	PRIMARY KEY (id)
);

CREATE TABLE bill_topup_txs (
	id INTEGER NOT NULL, 
	import_id INTEGER NOT NULL, 
	date VARCHAR(20) NOT NULL, 
	"desc" VARCHAR(300) NOT NULL, 
	currency VARCHAR(10) NOT NULL, 
	amount FLOAT NOT NULL, 
	sign INTEGER NOT NULL, 
	cny_fen BIGINT, 
	fx_rate FLOAT, 
	fx_note VARCHAR(60) NOT NULL, 
	payment VARCHAR(120) NOT NULL, 
	tx_type VARCHAR(20) NOT NULL, 
	is_refund BOOLEAN NOT NULL, 
	PRIMARY KEY (id)
);

CREATE TABLE bundle_region_prices (
	id INTEGER NOT NULL, 
	bundle_id INTEGER NOT NULL, 
	region_code VARCHAR(10) NOT NULL, 
	currency VARCHAR(10), 
	price BIGINT, 
	original_price BIGINT, 
	discount_percent INTEGER NOT NULL, 
	bundle_base_discount INTEGER NOT NULL, 
	price_status VARCHAR(20) NOT NULL, 
	cny_fen BIGINT, 
	discount_end_ts INTEGER, 
	app_ids JSON, 
	crawled_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE bundles (
	id INTEGER NOT NULL, 
	bundle_id INTEGER NOT NULL, 
	name VARCHAR(512) NOT NULL, 
	must_purchase_as_set INTEGER NOT NULL, 
	item_kind INTEGER NOT NULL, 
	header_image VARCHAR(1024), 
	is_lowest BOOLEAN NOT NULL, 
	min_cny_fen BIGINT, 
	diff_fen INTEGER DEFAULT '0' NOT NULL, 
	smart_score FLOAT, 
	url VARCHAR(1024), 
	app_ids JSON, 
	view_count INTEGER NOT NULL, 
	updated_at DATETIME, 
	PRIMARY KEY (id), 
	UNIQUE (bundle_id)
);

CREATE TABLE catalog_removals (
	appid BIGINT NOT NULL, 
	reason VARCHAR(200), 
	removed_at DATETIME, 
	PRIMARY KEY (appid)
);

CREATE TABLE challenge_progress (
	steamid VARCHAR(20) NOT NULL,
	challenge_id VARCHAR(40) NOT NULL,
	progress INTEGER NOT NULL,
	status VARCHAR(12) NOT NULL,
	completed_at DATETIME,
	claimed_at DATETIME,
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (steamid, challenge_id)
);

CREATE TABLE crawl_jobs (
	id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, 
	kind VARCHAR(20) NOT NULL, 
	status VARCHAR(20) NOT NULL, 
	mode VARCHAR(10), 
	regions_json JSON, 
	stats_json JSON, 
	started_at DATETIME, 
	finished_at DATETIME, 
	error TEXT, 
	cycle_id INTEGER,
	notification_scan_json JSON,
	event_retry_json JSON
);

CREATE TABLE crawl_regions (
	code VARCHAR(10) NOT NULL, 
	name VARCHAR(50) NOT NULL, 
	currency VARCHAR(10) NOT NULL, 
	enabled BOOLEAN NOT NULL, 
	sort INTEGER NOT NULL, 
	updated_at DATETIME, 
	PRIMARY KEY (code)
);

CREATE TABLE discovery_candidates (
	appid BIGINT NOT NULL, 
	stage VARCHAR(16) NOT NULL DEFAULT 'discovered', 
	score REAL NOT NULL DEFAULT 0, 
	sources_json JSON NOT NULL DEFAULT '[]', 
	source_hits INTEGER NOT NULL DEFAULT 1, 
	best_rank INTEGER, 
	low_score_streak INTEGER NOT NULL DEFAULT 0, 
	reason VARCHAR(200), 
	first_seen_at DATETIME NOT NULL, 
	last_seen_at DATETIME NOT NULL, 
	last_probed_at DATETIME, 
	last_evaluated_at DATETIME, 
	cooldown_until DATETIME, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (appid)
);

CREATE TABLE edition_overrides (
	appid BIGINT NOT NULL, 
	sub_id INTEGER NOT NULL, 
	edition_key VARCHAR(80) NOT NULL, 
	edition_label VARCHAR(100), 
	region_variant VARCHAR(40), 
	replaces_sub_id INTEGER, 
	note VARCHAR(200), 
	updated_at DATETIME, 
	PRIMARY KEY (appid, sub_id)
);

CREATE TABLE fact_notices (
	id INTEGER NOT NULL, 
	source VARCHAR(24) NOT NULL, 
	kind VARCHAR(24) NOT NULL, 
	fact_key TEXT NOT NULL, 
	data JSON, 
	occurred_at DATETIME, 
	PRIMARY KEY (id), 
	UNIQUE (fact_key)
);

CREATE TABLE family_groups (
	steamid VARCHAR(20) NOT NULL, 
	family_groupid VARCHAR(40), 
	family_name VARCHAR(120), 
	members_json JSON, 
	fetch_ok BOOLEAN NOT NULL, 
	last_error VARCHAR(300), 
	member_count INTEGER NOT NULL, 
	updated_at DATETIME NOT NULL, 
	play_json JSON, 
	PRIMARY KEY (steamid)
);

CREATE TABLE family_library_snapshots (
	appid BIGINT NOT NULL, 
	family_groupid VARCHAR(40) NOT NULL, 
	name VARCHAR(300), 
	owners_json JSON, 
	time_acquired BIGINT NOT NULL, 
	presence INTEGER NOT NULL, 
	excluded BOOLEAN NOT NULL, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (appid, family_groupid)
);

CREATE TABLE follow_group_items (
	group_id INTEGER NOT NULL, 
	appid BIGINT NOT NULL, 
	name_cn VARCHAR(200) NOT NULL DEFAULT '', 
	added_at DATETIME NOT NULL, 
	price_fen BIGINT, 
	discount INTEGER, 
	history_low_fen BIGINT, 
	history_low_discount INTEGER, 
	history_low_at VARCHAR(10), 
	hl_flag INTEGER, 
	history_low_state VARCHAR(24), 
	PRIMARY KEY (group_id, appid)
);

CREATE TABLE follow_groups (
	id INTEGER PRIMARY KEY AUTOINCREMENT, 
	kind VARCHAR(16) NOT NULL DEFAULT 'shared', 
	name VARCHAR(100) NOT NULL, 
	sharer_id VARCHAR(40) NOT NULL DEFAULT '', 
	sharer_name VARCHAR(100) NOT NULL DEFAULT '', 
	sharer_key VARCHAR(80) NOT NULL DEFAULT '', 
	share_updated_at VARCHAR(40), 
	share_signature VARCHAR(160) NOT NULL DEFAULT '', 
	created_at DATETIME NOT NULL, 
	updated_at DATETIME NOT NULL
);

CREATE TABLE fx_rate_history (
	id INTEGER NOT NULL, 
	currency_code VARCHAR(10) NOT NULL, 
	rate_to_cny FLOAT NOT NULL, 
	source VARCHAR(30), 
	fetched_at DATETIME, 
	rate_date DATE, 
	source_kind VARCHAR(12), 
	observed_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE fx_rates (
	currency_code VARCHAR(10) NOT NULL, 
	rate_to_cny FLOAT NOT NULL, 
	fetched_at DATETIME, 
	PRIMARY KEY (currency_code)
);

CREATE TABLE game_current_prices (
	appid BIGINT NOT NULL, 
	region_code VARCHAR(10) NOT NULL, 
	currency VARCHAR(10), 
	price BIGINT, 
	original_price BIGINT, 
	discount_percent INTEGER NOT NULL, 
	sub_id INTEGER, 
	price_status VARCHAR(20) NOT NULL, 
	fail_count INTEGER NOT NULL, 
	cny_fen BIGINT, 
	discount_end_ts INTEGER, 
	attempt_outcome VARCHAR(10), 
	steam_answer VARCHAR(12), 
	last_success_at DATETIME, 
	updated_at DATETIME, 
	observed_sub_ids TEXT,
	PRIMARY KEY (appid, region_code)
);

CREATE TABLE game_aliases (
	appid BIGINT NOT NULL PRIMARY KEY,
	aliases TEXT NOT NULL CHECK (json_type(aliases) = 'array')
);

CREATE TABLE game_notes (
	account TEXT NOT NULL,
	appid BIGINT NOT NULL,
	note TEXT NOT NULL,
	PRIMARY KEY (account,appid)
);

CREATE TABLE game_pass_arrivals (
	product_id TEXT NOT NULL,
	appid BIGINT,
	region TEXT NOT NULL,
	platform TEXT NOT NULL,
	source_title TEXT NOT NULL,
	source_title_cn TEXT NOT NULL DEFAULT '',
	cover_url TEXT NOT NULL DEFAULT '',
	starts_at TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL CHECK(kind IN ('recent','upcoming')),
	observed_at TEXT NOT NULL,
	UNIQUE (appid,region,platform),
	PRIMARY KEY (product_id,region,platform)
);

CREATE TABLE game_pass_departures (
	appid BIGINT,
	region TEXT NOT NULL,
	platform TEXT NOT NULL,
	leaves_on TEXT NOT NULL,
	source_url TEXT NOT NULL,
	source_mode TEXT NOT NULL DEFAULT 'online',
	observed_at TEXT NOT NULL,
	source_title TEXT COLLATE NOCASE,
	cover_url TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL DEFAULT '',
	UNIQUE (source_title,region,platform),
	PRIMARY KEY (appid,region,platform)
);

CREATE TABLE game_name_lookup (
	appid BIGINT NOT NULL, 
	state VARCHAR(12) NOT NULL, 
	checked_at DATETIME NOT NULL, 
	PRIMARY KEY (appid)
);

CREATE TABLE game_price_history (
	id INTEGER NOT NULL, 
	appid BIGINT NOT NULL, 
	region_code VARCHAR(10) NOT NULL, 
	currency VARCHAR(10), 
	price BIGINT, 
	original_price BIGINT, 
	discount_percent INTEGER NOT NULL, 
	sub_id INTEGER, 
	is_gold BOOLEAN NOT NULL, 
	version_suffix VARCHAR(100), 
	is_bundle BOOLEAN NOT NULL, 
	price_status VARCHAR(20) NOT NULL, 
	cny_fen BIGINT, 
	discount_end_ts INTEGER, 
	discount_desc VARCHAR(60), 
	bundle_id INTEGER, 
	bundle_discount_pct INTEGER, 
	steam_event_key VARCHAR(60), 
	source VARCHAR(20) DEFAULT 'steam' NOT NULL, 
	product_unknown BOOLEAN DEFAULT '0' NOT NULL, 
	snapshot_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE game_sub_catalog (
	appid BIGINT NOT NULL, 
	sub_id INTEGER NOT NULL, 
	raw_name VARCHAR(255), 
	edition_key VARCHAR(80) NOT NULL DEFAULT '', 
	edition_label VARCHAR(100), 
	region_variant VARCHAR(40), 
	is_gold BOOLEAN NOT NULL DEFAULT '0', 
	is_bundle BOOLEAN NOT NULL DEFAULT '0', 
	is_upgrade BOOLEAN NOT NULL DEFAULT '0', 
	source VARCHAR(20) NOT NULL DEFAULT 'steam', 
	last_seen_at DATETIME, 
	updated_at DATETIME, 
	PRIMARY KEY (appid, sub_id)
);

CREATE TABLE game_tags (
	appid BIGINT NOT NULL, 
	tagid INTEGER NOT NULL, 
	weight INTEGER NOT NULL, 
	PRIMARY KEY (appid, tagid)
)
 WITHOUT ROWID

;

CREATE TABLE games (
	appid BIGINT NOT NULL,
	name VARCHAR(512) NOT NULL,
	name_en VARCHAR(512),
	name_cn VARCHAR(512),
	name_cn_source VARCHAR(20),
	type VARCHAR(20),
	header_image VARCHAR(1024), 
	store_url VARCHAR(1024), 
	chinese_support VARCHAR(50), 
	family_sharing BOOLEAN NOT NULL, 
	trading_cards BOOLEAN NOT NULL, 
	xgp_tier VARCHAR(50), 
	is_epic BOOLEAN NOT NULL, 
	epic_date VARCHAR(100), 
	is_hb BOOLEAN NOT NULL, 
	hb_data VARCHAR(100), 
	bundle_count INTEGER, 
	series_id VARCHAR(100), 
	hl_flag INTEGER NOT NULL,
	pp_flag INTEGER NOT NULL,
	pp_changed_at DATETIME,
	history_low_state VARCHAR(24),
	min_cny_fen BIGINT,
	diff_fen INTEGER NOT NULL, 
	smart_score FLOAT, 
	is_adult BOOLEAN NOT NULL, 
	is_visual_novel BOOLEAN NOT NULL, 
	release_date VARCHAR(50), 
	removed_at DATETIME, 
	removed_strikes INTEGER NOT NULL, 
	free_kind VARCHAR(10), 
	promo_end_at BIGINT, 
	developers JSON, 
	publishers JSON, 
	positive_rate INTEGER, 
	positive_reviews INTEGER NOT NULL, 
	review_count INTEGER NOT NULL, 
	metacritic_score INTEGER, 
	metacritic_url VARCHAR(1024), 
	metacritic_user_score INTEGER, 
	metacritic_user_verdict VARCHAR(64), 
	metacritic_user_url VARCHAR(1024), 
	opencritic_score INTEGER, 
	opencritic_verdict VARCHAR(64), 
	opencritic_url VARCHAR(1024), 
	ratings_updated_at DATETIME, 
	view_count INTEGER NOT NULL, 
	created_at DATETIME, 
	updated_at DATETIME, 
	is_imported BOOLEAN NOT NULL DEFAULT 0,
	imported_source VARCHAR(200) NOT NULL DEFAULT '',
	imported_at DATETIME,
	PRIMARY KEY (appid)
);

CREATE VIRTUAL TABLE games_name_fts USING fts5(appid UNINDEXED, name_bi);

CREATE TABLE health_observations (
	id INTEGER NOT NULL, 
	node_id VARCHAR(64) NOT NULL, 
	level VARCHAR(2) NOT NULL, 
	ok BOOLEAN NOT NULL, 
	latency_ms INTEGER, 
	detail TEXT, 
	observed_at DATETIME, 
	run_id INTEGER, 
	channel VARCHAR(16), 
	target VARCHAR(500), 
	PRIMARY KEY (id)
);

CREATE TABLE health_runs (
	id INTEGER NOT NULL, 
	channel VARCHAR(16) NOT NULL, 
	subscription_id INTEGER, 
	started_at DATETIME NOT NULL, 
	finished_at DATETIME, 
	duration_ms INTEGER, 
	total INTEGER NOT NULL, 
	steam_ok INTEGER NOT NULL, 
	ip_known INTEGER NOT NULL, 
	failed INTEGER NOT NULL, 
	end_reason VARCHAR(30), 
	PRIMARY KEY (id)
);

CREATE TABLE history_backfill_state (
	appid BIGINT NOT NULL,
	region_code VARCHAR(10) NOT NULL,
	last_ok_at DATETIME,
	last_empty_at DATETIME,
	last_error_at DATETIME,
	last_error VARCHAR(200),
	points_stored INTEGER NOT NULL,
	updated_at DATETIME,
	PRIMARY KEY (appid, region_code)
);

CREATE TABLE history_tasks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	dedup_key VARCHAR(120) NOT NULL,
	source VARCHAR(40) NOT NULL,
	kind VARCHAR(20) NOT NULL,
	scope_json TEXT NOT NULL,
	state VARCHAR(16) NOT NULL DEFAULT 'pending',
	priority INTEGER NOT NULL DEFAULT 3,
	batches_done INTEGER NOT NULL DEFAULT 0,
	batches_total INTEGER NOT NULL DEFAULT 0,
	rows_stored INTEGER NOT NULL DEFAULT 0,
	checkpoint_json TEXT,
	retries INTEGER NOT NULL DEFAULT 0,
	last_error VARCHAR(500),
	created_at DATETIME NOT NULL,
	started_at DATETIME,
	updated_at DATETIME NOT NULL,
	finished_at DATETIME
);
CREATE UNIQUE INDEX ux_history_tasks_active ON history_tasks(dedup_key) WHERE state IN ('pending','running','partial','retry_pending');
CREATE INDEX ix_history_tasks_state ON history_tasks(state, priority, created_at);

CREATE TABLE history_coverage (
	appid BIGINT NOT NULL,
	region_code VARCHAR(10) NOT NULL,
	product VARCHAR(20) NOT NULL DEFAULT 'standard',
	source VARCHAR(40) NOT NULL,
	earliest_at DATETIME,
	latest_at DATETIME,
	verified_json TEXT,
	gaps_json TEXT,
	state VARCHAR(12) NOT NULL DEFAULT 'unknown',
	evidence VARCHAR(400),
	last_collection_at DATETIME,
	last_result VARCHAR(300),
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (appid, region_code, product, source)
);

CREATE TABLE monitor_exclusions (
	id INTEGER NOT NULL, 
	target_type VARCHAR(16) NOT NULL, 
	target_id BIGINT NOT NULL, 
	reason VARCHAR(200), 
	active BOOLEAN NOT NULL, 
	created_at DATETIME, 
	cleared_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE monitor_sources (
	id INTEGER NOT NULL, 
	target_type VARCHAR(16) NOT NULL, 
	target_id BIGINT NOT NULL, 
	source VARCHAR(32) NOT NULL, 
	priority INTEGER NOT NULL, 
	active BOOLEAN NOT NULL, 
	created_at DATETIME, 
	updated_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE monitor_targets (
	id INTEGER NOT NULL, 
	target_type VARCHAR(16) NOT NULL, 
	target_id BIGINT NOT NULL, 
	created_at DATETIME, 
	updated_at DATETIME, 
	activated_at DATETIME, 
	released_at DATETIME, 
	excluded_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE notification_candidates (
	id INTEGER NOT NULL, 
	source_kind VARCHAR(16) DEFAULT 'price_event' NOT NULL, 
	event_id INTEGER NOT NULL, 
	cycle_id INTEGER NOT NULL, 
	appid INTEGER NOT NULL, 
	region_code VARCHAR(8), 
	event_type VARCHAR(32) NOT NULL, 
	category VARCHAR(16) NOT NULL, 
	recipient VARCHAR(200) NOT NULL, 
	status VARCHAR(12) NOT NULL, 
	reason TEXT, 
	attempts INTEGER NOT NULL, 
	last_error TEXT, 
	created_at DATETIME, 
	updated_at DATETIME, 
	delivered_at DATETIME, 
	delivery_history_json JSON, 
	payload_json JSON, 
	due_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE preset_games (
	appid BIGINT NOT NULL, 
	name VARCHAR(512), 
	source VARCHAR(80) NOT NULL, 
	added_at DATETIME, 
	PRIMARY KEY (appid)
);

CREATE TABLE price_alerts (
	id INTEGER NOT NULL, 
	appid BIGINT NOT NULL, 
	region VARCHAR(10) NOT NULL, 
	target_type VARCHAR(20) NOT NULL, 
	target_value FLOAT, 
	active BOOLEAN NOT NULL, 
	created_at DATETIME, 
	last_triggered_at DATETIME, 
	repeat_mode VARCHAR(10) NOT NULL, 
	repeat_hours INTEGER NOT NULL, 
	config_json JSON, 
	PRIMARY KEY (id)
);

CREATE TABLE price_cycles (
	id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, 
	kind VARCHAR(20) NOT NULL, 
	status VARCHAR(20) NOT NULL, 
	scope VARCHAR(20) NOT NULL, 
	expected_json JSON, 
	specs_json JSON, 
	notification_scan_json JSON, 
	started_at DATETIME, 
	running_at DATETIME, 
	repairing_at DATETIME, 
	finalizing_at DATETIME, 
	finished_at DATETIME, 
	error TEXT, 
	batches_expected INTEGER, 
	batches_done INTEGER, 
	targets_total INTEGER, 
	targets_done INTEGER, 
	units_expected INTEGER, 
	units_ok INTEGER, 
	units_locked INTEGER, 
	units_failed INTEGER, 
	units_missing INTEGER, 
	units_blocked INTEGER, 
	units_unobserved INTEGER, 
	stale_count INTEGER,
	event_retry_json JSON
);

CREATE TABLE price_events (
	id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, 
	cycle_id INTEGER NOT NULL, 
	appid INTEGER NOT NULL, 
	region_code VARCHAR(8), 
	event_type VARCHAR(32) NOT NULL, 
	previous_json JSON, 
	current_json JSON, 
	occurred_at DATETIME, 
	created_at DATETIME
);

CREATE TABLE proxies (
	id INTEGER NOT NULL, 
	label VARCHAR(100), 
	scheme VARCHAR(10) NOT NULL, 
	host VARCHAR(255) NOT NULL, 
	port INTEGER NOT NULL, 
	username VARCHAR(255), 
	password VARCHAR(255), 
	enabled BOOLEAN NOT NULL, 
	status VARCHAR(20) NOT NULL, 
	latency_ms INTEGER, 
	consecutive_failures INTEGER NOT NULL, 
	last_checked_at DATETIME, 
	created_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE proxy_events (
	id INTEGER NOT NULL, 
	ts DATETIME, 
	kind VARCHAR(20) NOT NULL, 
	target VARCHAR(255), 
	proxy_label VARCHAR(100), 
	status_code INTEGER, 
	duration_ms INTEGER, 
	error TEXT, 
	PRIMARY KEY (id)
);

CREATE TABLE proxy_job_runs (
	id INTEGER NOT NULL, 
	status VARCHAR(16) NOT NULL, 
	kind VARCHAR(16) NOT NULL, 
	crawl_job_id INTEGER, 
	started_at DATETIME, 
	finished_at DATETIME, 
	duration_ms INTEGER, 
	regions_json JSON, 
	workers INTEGER, 
	proxy_url VARCHAR(120), 
	pool_sha256 VARCHAR(64), 
	pool_node_count INTEGER, 
	pool_exit_ip_count INTEGER, 
	selected_node VARCHAR(400), 
	node_exit_ip VARCHAR(64), 
	subscription_ids_json JSON, 
	snapshot_ids_json JSON, 
	task_count INTEGER, 
	success_count INTEGER, 
	error_count INTEGER, 
	error_summary JSON, 
	created_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE proxy_nodes (
	id INTEGER NOT NULL, 
	node_id VARCHAR(64) NOT NULL, 
	runtime_name VARCHAR(400) NOT NULL, 
	proxy_type VARCHAR(32) NOT NULL, 
	server VARCHAR(255), 
	normalized_config JSON, 
	state VARCHAR(16) NOT NULL, 
	first_seen DATETIME, 
	subscription_id INTEGER, 
	original_name VARCHAR(255), 
	last_seen DATETIME, 
	last_source_seen DATETIME, 
	last_l0_at DATETIME, 
	l0_delay_ms INTEGER, 
	last_l1_at DATETIME, 
	last_l2_at DATETIME, 
	exit_ip VARCHAR(64), 
	consecutive_failures INTEGER NOT NULL, 
	cooldown_until DATETIME, 
	PRIMARY KEY (id), 
	UNIQUE (node_id), 
	UNIQUE (runtime_name)
);

CREATE TABLE proxy_run_exits (
	id INTEGER NOT NULL, 
	run_id INTEGER NOT NULL, 
	exit_ip VARCHAR(64) NOT NULL, 
	endpoint VARCHAR(32) NOT NULL, 
	node VARCHAR(400), 
	requests INTEGER NOT NULL, 
	success INTEGER NOT NULL, 
	e429 INTEGER NOT NULL, 
	e4xx INTEGER NOT NULL, 
	e5xx INTEGER NOT NULL, 
	timeout INTEGER NOT NULL, 
	connect_error INTEGER NOT NULL, 
	other INTEGER NOT NULL, 
	duration_ms INTEGER NOT NULL, 
	created_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE proxy_subscriptions (
	id INTEGER NOT NULL, 
	kind VARCHAR(10) NOT NULL, 
	url TEXT NOT NULL, 
	label VARCHAR(100), 
	created_at DATETIME, 
	last_imported_at DATETIME, 
	last_stats JSON, 
	deprecated BOOLEAN NOT NULL, 
	deprecated_at DATETIME, 
	deprecated_reason VARCHAR(200), 
	admission_status VARCHAR(16) DEFAULT 'ACTIVE' NOT NULL, 
	last_fetch_at DATETIME, 
	last_fetch_status VARCHAR(32), 
	last_success_at DATETIME, 
	last_error VARCHAR(500), 
	cache_url_identity VARCHAR(64), 
	auto_refresh BOOLEAN DEFAULT '1' NOT NULL, snapshot_sha256 VARCHAR(64), snapshot_version INTEGER DEFAULT 0, 
	PRIMARY KEY (id)
);

CREATE TABLE redeem_activations (
	id INTEGER NOT NULL, 
	created_at DATETIME NOT NULL, 
	kind VARCHAR(10) NOT NULL, 
	status VARCHAR(10) NOT NULL, 
	product_key VARCHAR(120) NOT NULL, 
	subid VARCHAR(40) NOT NULL, 
	sub_name VARCHAR(300) NOT NULL, 
	detail VARCHAR(300) NOT NULL, 
	raw TEXT NOT NULL, 
	steamid VARCHAR(32) NOT NULL, 
	PRIMARY KEY (id)
);

CREATE TABLE share_identity (
	id INTEGER PRIMARY KEY CHECK (id = 1), 
	sharer_id VARCHAR(40) NOT NULL, 
	public_key VARCHAR(80) NOT NULL, 
	private_key VARCHAR(120) NOT NULL, 
	display_name VARCHAR(100) NOT NULL DEFAULT '', 
	created_at DATETIME NOT NULL, 
	updated_at DATETIME NOT NULL
);

CREATE TABLE steam_accounts (
	steam_id VARCHAR(20) NOT NULL, 
	cookies TEXT NOT NULL, 
	persona_name VARCHAR(100) NOT NULL, 
	avatar_url VARCHAR(300) NOT NULL, 
	wallet_json JSON, 
	is_active BOOLEAN NOT NULL, 
	is_online BOOLEAN NOT NULL, 
	in_game VARCHAR(200) NOT NULL, 
	bound_at DATETIME, 
	wallet_checked_at DATETIME, 
	online_checked_at DATETIME, 
	wallet_error VARCHAR(300) NOT NULL, 
	wallet_backoff_level INTEGER NOT NULL, 
	wallet_fail_streak INTEGER NOT NULL, 
	wallet_frozen BOOLEAN NOT NULL, 
	PRIMARY KEY (steam_id)
);

CREATE TABLE steam_events (
	id INTEGER NOT NULL, 
	event_key VARCHAR(60) NOT NULL, 
	category VARCHAR(20) NOT NULL, 
	name_en VARCHAR(120) NOT NULL, 
	name_zh VARCHAR(120), 
	start_date DATE NOT NULL, 
	end_date DATE NOT NULL, 
	precise_start_ts BIGINT, 
	precise_end_ts BIGINT, 
	store_url VARCHAR(200), 
	source_updated_at DATETIME, 
	PRIMARY KEY (id), 
	UNIQUE (event_key)
);

CREATE TABLE subscription_snapshots (
	id INTEGER NOT NULL, 
	subscription_id INTEGER NOT NULL, 
	sha256 VARCHAR(64) NOT NULL, 
	format VARCHAR(16) NOT NULL, 
	raw_path VARCHAR(500), 
	url VARCHAR(500), 
	node_count INTEGER NOT NULL, 
	status VARCHAR(16) NOT NULL, 
	http_status INTEGER, 
	content_type VARCHAR(100), 
	source_channel VARCHAR(32), 
	source_egress VARCHAR(100), 
	profile_title VARCHAR(100), 
	content_disposition VARCHAR(255), 
	userinfo VARCHAR(500), 
	duration_ms INTEGER, 
	attempts_json TEXT, 
	provider_nodes_json TEXT, 
	error TEXT, 
	fetched_at DATETIME, 
	PRIMARY KEY (id)
);

CREATE TABLE tags (
	tagid INTEGER NOT NULL, 
	name_zh VARCHAR(100), 
	name_en VARCHAR(100), 
	updated_at DATETIME, 
	PRIMARY KEY (tagid)
);

CREATE TABLE tracked_accounts (
	steamid VARCHAR(20) NOT NULL, 
	platform VARCHAR(24) NOT NULL DEFAULT 'steam', 
	external_id VARCHAR(64), 
	auth_mode VARCHAR(24) NOT NULL DEFAULT '', 
	label VARCHAR(100), 
	persona_name VARCHAR(100), 
	avatar_url VARCHAR(500), 
	kinds_json JSON, 
	last_sync_at DATETIME, 
	created_at DATETIME, 
	wishlist_synced_at DATETIME,
	PRIMARY KEY (steamid)
);

CREATE TABLE wishlist_imports (
	steamid TEXT PRIMARY KEY REFERENCES tracked_accounts(steamid) ON DELETE CASCADE,
	source TEXT NOT NULL REFERENCES tracked_accounts(steamid) ON DELETE CASCADE,
	state_json TEXT NOT NULL
);

CREATE TABLE wishlist_items (
	steamid VARCHAR(20) NOT NULL, 
	appid BIGINT NOT NULL, 
	added_at DATETIME, 
	active BOOLEAN NOT NULL, 
	owned BOOLEAN NOT NULL, 
	manual BOOLEAN NOT NULL, 
	wishlisted BOOLEAN NOT NULL, 
	manual_pool BOOLEAN NOT NULL, 
	excluded BOOLEAN NOT NULL, 
	board_pool BOOLEAN NOT NULL, 
	steam_priority INTEGER,
	wishlist_new_at DATETIME,
	PRIMARY KEY (steamid, appid)
);

CREATE TABLE xp_events (
	id INTEGER NOT NULL, 
	steamid VARCHAR(20) NOT NULL, 
	source VARCHAR(24) NOT NULL, 
	source_ref VARCHAR(220) NOT NULL, 
	xp INTEGER NOT NULL, 
	multiplier FLOAT NOT NULL, 
	note VARCHAR(220), 
	created_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	CONSTRAINT uq_xp_events_sid_src_ref UNIQUE (steamid, source, source_ref)
);

CREATE INDEX ix_achievement_states_sid_achieved_unlock ON achievement_states (steamid, achieved, unlock_time);

CREATE INDEX ix_agent_memories_category ON agent_memories (category);

CREATE INDEX ix_agent_memories_key ON agent_memories ("key");

CREATE INDEX ix_agent_run_session ON agent_runs (session_id, created_at);

CREATE INDEX ix_agent_run_status ON agent_runs (status);

CREATE INDEX ix_bcg_import_acq ON bill_cdk_games (import_id, acq);

CREATE INDEX ix_bgt_import_date ON bill_game_txs (import_id, date);

CREATE INDEX ix_bgt_import_type ON bill_game_txs (import_id, tx_type);

CREATE INDEX ix_bill_cdk_games_import_id ON bill_cdk_games (import_id);

CREATE INDEX ix_bill_game_txs_import_id ON bill_game_txs (import_id);

CREATE INDEX ix_bill_imports_steam_id ON bill_imports (steam_id);

CREATE INDEX ix_bill_topup_txs_import_id ON bill_topup_txs (import_id);

CREATE INDEX ix_brp_bundle_region ON bundle_region_prices (bundle_id, region_code);

CREATE INDEX ix_btt_import_date ON bill_topup_txs (import_id, date);

CREATE INDEX ix_bundles_diff_fen ON bundles(diff_fen DESC);

CREATE INDEX ix_crawl_jobs_cycle ON crawl_jobs (cycle_id);

CREATE INDEX ix_crawl_jobs_notification_scan ON crawl_jobs (id) WHERE cycle_id IS NULL AND json_extract(notification_scan_json,'$.state') IN('pending','scanning');

CREATE INDEX ix_crawl_jobs_event_retry ON crawl_jobs (id) WHERE event_retry_json IS NOT NULL;

CREATE INDEX ix_price_cycles_event_retry ON price_cycles (id) WHERE event_retry_json IS NOT NULL;

CREATE INDEX ix_crawl_jobs_started_at ON crawl_jobs (started_at);

CREATE INDEX ix_crawl_jobs_status ON crawl_jobs (status);

CREATE INDEX ix_discovery_candidates_stage ON discovery_candidates (stage, score DESC);

CREATE INDEX ix_family_groups_family_groupid ON family_groups (family_groupid);

CREATE INDEX ix_family_library_snapshots_family_groupid ON family_library_snapshots (family_groupid);

CREATE INDEX ix_follow_group_items_appid ON follow_group_items (appid);

CREATE INDEX ix_frh_currency_id ON fx_rate_history(currency_code, id);

CREATE INDEX ix_game_tags_tagid ON game_tags (tagid);

CREATE INDEX ix_games_diff_fen ON games(diff_fen DESC);

CREATE INDEX ix_games_series_cn ON games (series_bucket_v1(name,name_en,2));

CREATE INDEX ix_games_series_en ON games (series_bucket_v1(name,name_en,0));

CREATE INDEX ix_games_series_en2 ON games (series_bucket_v1(name,name_en,1));

CREATE INDEX ix_games_series_id ON games (series_id);

CREATE INDEX ix_games_type ON games (type);

CREATE INDEX ix_games_updated ON games (updated_at);

CREATE INDEX ix_gcp_appid_status_cny ON game_current_prices (appid, price_status, cny_fen);

CREATE INDEX ix_gcp_last_success_at ON game_current_prices (last_success_at);

CREATE INDEX ix_gcp_region_cny ON game_current_prices (region_code, cny_fen);

CREATE INDEX ix_gcp_region_status_app_price ON game_current_prices (region_code, price_status, appid, price, cny_fen, discount_percent);

CREATE INDEX ix_gcp_status ON game_current_prices (price_status);

CREATE INDEX ix_gcp_status_updated ON game_current_prices (price_status, updated_at);

CREATE INDEX ix_gcp_updated ON game_current_prices (updated_at);

CREATE INDEX ix_gph_snapshot_at ON game_price_history(snapshot_at);

CREATE INDEX ix_gsc_appid_edition ON game_sub_catalog (appid, edition_key);

CREATE INDEX ix_health_observations_node_id ON health_observations (node_id);

CREATE INDEX ix_health_observations_node_observed ON health_observations (node_id, observed_at);

CREATE INDEX ix_health_observations_run_id ON health_observations (run_id);

CREATE INDEX ix_health_runs_channel ON health_runs (channel);

CREATE INDEX ix_health_runs_subscription_id ON health_runs (subscription_id);

CREATE INDEX ix_monitor_exclusion_target ON monitor_exclusions (target_type, target_id);

CREATE INDEX ix_monitor_source_lookup ON monitor_sources (source, active);

CREATE INDEX ix_monitor_source_target ON monitor_sources (target_type, target_id);

CREATE INDEX ix_notification_cycle ON notification_candidates (cycle_id);

CREATE INDEX ix_notification_status ON notification_candidates (status);

CREATE INDEX ix_pjr_node_started ON proxy_job_runs (selected_node, started_at);

CREATE INDEX ix_pre_run_exit ON proxy_run_exits (run_id, exit_ip);

CREATE INDEX ix_preset_source ON preset_games (source);

CREATE INDEX ix_price_cycle_status ON price_cycles (status, started_at);

CREATE INDEX ix_price_events_appid ON price_events (appid, occurred_at);

CREATE INDEX ix_price_events_cycle ON price_events (cycle_id);

CREATE INDEX ix_price_events_type_time ON price_events (event_type, occurred_at DESC, id DESC);

CREATE INDEX ix_proxy_job_runs_started_at ON proxy_job_runs (started_at);

CREATE INDEX ix_proxy_job_runs_status ON proxy_job_runs (status);

CREATE INDEX ix_proxy_nodes_exit_ip ON proxy_nodes (exit_ip);

CREATE INDEX ix_proxy_nodes_subscription_id ON proxy_nodes (subscription_id);

CREATE INDEX ix_proxy_run_exits_run_id ON proxy_run_exits (run_id);

CREATE INDEX ix_ra_created ON redeem_activations (created_at);

CREATE INDEX ix_subscription_snapshots_subscription_id ON subscription_snapshots (subscription_id);

CREATE INDEX ix_wishlist_items_appid_active ON wishlist_items (appid, active);

CREATE INDEX ix_xp_events_sid_created ON xp_events (steamid, created_at);

CREATE UNIQUE INDEX ux_frh_currency_date ON fx_rate_history (currency_code, rate_date);

CREATE UNIQUE INDEX ux_gph_snapshot ON game_price_history (appid, region_code, snapshot_at, COALESCE(sub_id, -1), COALESCE(price, 0), COALESCE(is_gold, 0));

CREATE UNIQUE INDEX ux_monitor_exclusion_active ON monitor_exclusions (target_type, target_id) WHERE active = 1;

CREATE UNIQUE INDEX ux_monitor_source ON monitor_sources (target_type, target_id, source);

CREATE UNIQUE INDEX ux_monitor_target ON monitor_targets (target_type, target_id);

CREATE UNIQUE INDEX ux_notification_candidate ON notification_candidates(source_kind,event_id,recipient);

CREATE UNIQUE INDEX ux_price_event_identity ON price_events (cycle_id, appid, COALESCE(region_code, ''), event_type);

CREATE TRIGGER games_name_bi_ad AFTER DELETE ON games BEGIN DELETE FROM games_name_fts WHERE rowid = old.appid; END;

CREATE TRIGGER games_name_bi_ai AFTER INSERT ON games BEGIN INSERT INTO games_name_fts(rowid, appid, name_bi) VALUES (new.appid, new.appid, name_index(new.name, new.name_en, new.name_cn, (SELECT aliases FROM game_aliases WHERE appid = new.appid))); END;

CREATE TRIGGER games_name_bi_au AFTER UPDATE OF appid, name, name_en, name_cn ON games WHEN old.appid IS NOT new.appid OR old.name IS NOT new.name OR old.name_en IS NOT new.name_en OR old.name_cn IS NOT new.name_cn BEGIN DELETE FROM games_name_fts WHERE rowid = old.appid; INSERT INTO games_name_fts(rowid, appid, name_bi) VALUES (new.appid, new.appid, name_index(new.name, new.name_en, new.name_cn, (SELECT aliases FROM game_aliases WHERE appid = new.appid))); END;

CREATE TRIGGER game_aliases_name_ai AFTER INSERT ON game_aliases BEGIN DELETE FROM games_name_fts WHERE rowid = new.appid; INSERT INTO games_name_fts(rowid, appid, name_bi) SELECT appid, appid, name_index(name, name_en, name_cn, new.aliases) FROM games WHERE appid = new.appid; END;

CREATE TRIGGER game_aliases_name_au AFTER UPDATE OF appid, aliases ON game_aliases WHEN old.appid IS NOT new.appid OR old.aliases IS NOT new.aliases BEGIN DELETE FROM games_name_fts WHERE rowid = old.appid; INSERT INTO games_name_fts(rowid, appid, name_bi) SELECT appid, appid, name_index(name, name_en, name_cn, NULL) FROM games WHERE appid = old.appid AND old.appid IS NOT new.appid; DELETE FROM games_name_fts WHERE rowid = new.appid; INSERT INTO games_name_fts(rowid, appid, name_bi) SELECT appid, appid, name_index(name, name_en, name_cn, new.aliases) FROM games WHERE appid = new.appid; END;

CREATE TRIGGER game_aliases_name_ad AFTER DELETE ON game_aliases BEGIN DELETE FROM games_name_fts WHERE rowid = old.appid; INSERT INTO games_name_fts(rowid, appid, name_bi) SELECT appid, appid, name_index(name, name_en, name_cn, NULL) FROM games WHERE appid = old.appid; END;
