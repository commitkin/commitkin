require "open3"
require "timeout"

# Discovers, deduplicates, and ranks diverse public Go consumers for a public Go library.
# Combines deps.dev metadata, public GitHub search, proxy.golang.org HTTP Range ZIP
# central-directory inspection, SSRF-safe vanity resolution, and Commitkin's Go runner
# AST/go/types analyzer. Produces static discovery suggestions only — never bypasses
# mutual-consent enrollment or Commitkin's unmodified go.mod/go.sum verification contract.
class GoPublicDiscovery
  DEFAULT_LIMIT = 10
  MAX_LIMIT = 15
  MAX_CANDIDATE_INSPECTIONS = 25
  ANALYZER_TIMEOUT_SECONDS = 30
  DIMINISHING_ALPHA = 0.5
  CLONE_JACCARD_THRESHOLD = 0.70
  CLONE_MIN_TESTS = 5

  GITHUB_MODULE_PREFIX = %r{\Agithub\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:/.*)?\z}i

  def initialize(library, limit: DEFAULT_LIMIT, proxy_client: GoProxyClient.new, deps_dev_client: DepsDevClient.new, analyzer: nil)
    @library = library
    @limit = limit.to_i.clamp(1, MAX_LIMIT)
    @proxy_client = proxy_client
    @deps_dev_client = deps_dev_client
    @analyzer = analyzer
  end

  def refresh!(target_symbols: [])
    return [] unless eligible?

    module_path = @library.name
    producer_version = @proxy_client.latest_version(module_path)
    producer_sources = fetch_producer_sources(module_path, producer_version)
    seeds = collect_seeds(module_path)
    excluded = excluded_repositories

    inspected = inspect_candidates(module_path, seeds, excluded)
    report = analyze_candidates(
      producer_module: module_path,
      producer_files: producer_sources&.files || {},
      target_symbols: Array(target_symbols).map(&:to_s),
      limit: @limit,
      candidates: inspected
    )

    persist_suggestions!(report.fetch("selected", []))
  end

  def eligible?
    @library.is_a?(Library::Go) && !@library.repository.private? && !@library.repository.archived? &&
      @library.repository.github_installation.active?
  end

  private

  def fetch_producer_sources(module_path, version)
    return nil if version.blank?

    @proxy_client.fetch_module_sources(module_path, version)
  rescue GoProxyClient::Error
    nil
  end

  def collect_seeds(module_path)
    owner = @library.repository.owner.downcase
    @library.repository.github_installation.with_rest_client do |api|
      result = api.search_code(%("#{module_path}" filename:go.mod), per_page: 30)
      seen = Set.new
      Array(result.items).filter_map do |item|
        repo = item.repository
        next unless repo && !repo.fork && !repo.private
        next if repo.full_name.blank? || repo.full_name.split("/", 2).first.downcase == owner

        manifest_path = item.path.to_s
        next unless File.basename(manifest_path) == "go.mod" && !manifest_path.include?("vendor/")
        next unless seen.add?([ repo.full_name.downcase, manifest_path ])

        { repository: repo.full_name, manifest_path: }
      end
    end
  rescue Octokit::Error, Faraday::Error
    []
  end

  def excluded_repositories
    names = Set.new
    names << @library.repository.full_name.downcase
    @library.consumers.includes(repository: { github_installation: :account }).find_each do |consumer|
      names << consumer.repository.full_name.downcase
    end
    @library.repository.producer_enrollments.includes(app: { github_installation: :account }).find_each do |enrollment|
      names << enrollment.app.full_name.downcase if enrollment.app
    end
    names
  end

  def inspect_candidates(producer_module, seeds, excluded)
    producer_owner = @library.repository.owner.downcase
    module_cache = {}
    seen_repos = Set.new
    candidates = []

    @library.repository.github_installation.with_rest_client do |api|
      seeds.each do |seed|
        break if candidates.size >= MAX_CANDIDATE_INSPECTIONS

        repo_name = seed[:repository].to_s.strip
        next if repo_name.blank?

        repo_key = repo_name.downcase
        next if repo_key.split("/", 2).first == producer_owner || excluded.include?(repo_key) || seen_repos.include?(repo_key)

        mod = read_declared_module(api, repo_name, seed[:manifest_path], producer_module)
        next if mod.blank? || producer_module_copy?(mod, producer_module)

        seen_repos.add(repo_key)
        meta = fetch_public_repo_metadata(api, repo_name)
        next unless meta

        # Defer canonical-module deduplication until the analyzer/deduplicator so a detached mirror
        # returned first by GitHub search cannot displace the canonical module owner.
        cached = module_cache[mod.downcase] ||= fetch_cached_module_bundle(mod)
        next unless cached

        candidates << {
          "repository" => meta[:full_name],
          "version" => cached[:version],
          "stars" => [ meta[:stars], cached[:deps_meta].stars_count ].max,
          "dependents" => 0,
          "scorecard" => cached[:deps_meta].scorecard_score,
          "vanity_source" => cached[:vanity_source],
          "go_mod" => cached[:sources].go_mod,
          "files" => cached[:sources].files
        }
      end
    end

    candidates
  end

  def fetch_cached_module_bundle(mod)
    version = @proxy_client.latest_version(mod)
    return nil if version.blank?

    sources = @proxy_client.fetch_module_sources(mod, version)
    resolved = @proxy_client.resolve_vanity_repo(mod, version)
    deps_meta = @deps_dev_client.module_metadata(mod, version)
    vanity_source = resolved&.dig(:source).presence || (deps_meta.source_repo.present? ? "deps_dev_source" : "")
    { version:, sources:, deps_meta:, vanity_source: }
  rescue GoProxyClient::Error
    nil
  end

  # Reads the exact matched go.mod file from GitHub so /v2+ suffixes, nested modules,
  # vanity domains, and case-sensitive paths are preserved when querying proxy.golang.org.
  def read_declared_module(api, repo_name, manifest_path, producer_module)
    return nil if manifest_path.blank?

    file = GitHub::API.unless_denied { api.contents(repo_name, path: manifest_path) }
    return nil unless file && file.type == "file" && file.content.present?

    manifest = GoManifest.parse(GitHub::API.decode_text(file.content))
    return nil unless manifest && manifest.name.present? && manifest.match(producer_module)

    manifest.name
  rescue Octokit::Error, Faraday::Error
    nil
  end

  def fetch_public_repo_metadata(api, repo_name)
    remote = GitHub::API.unless_denied { api.repository(repo_name) }
    return nil unless remote && !remote.private && !remote.archived && !remote.fork

    { full_name: remote.full_name.presence || repo_name, stars: remote.stargazers_count.to_i }
  rescue Octokit::Error, Faraday::Error
    nil
  end

  def analyze_candidates(producer_module:, producer_files:, target_symbols:, limit:, candidates:)
    return { "selected" => [] } if candidates.empty?

    payload = {
      "producer_module" => producer_module,
      "producer_files" => producer_files,
      "target_symbols" => target_symbols,
      "limit" => limit,
      "candidates" => candidates
    }

    return @analyzer.call(payload) if @analyzer

    if (binary = RunnerRelease.local_binary_path)
      result = run_go_analyzer(binary, payload)
      return result if result
    end

    analyze_in_ruby(payload)
  end

  def run_go_analyzer(binary, payload)
    stdout, _stderr, status = Timeout.timeout(ANALYZER_TIMEOUT_SECONDS) do
      Open3.capture3(binary, "go-discover", "--analyze-stdin", stdin_data: JSON.generate(payload))
    end
    return nil unless status.success?

    parsed = JSON.parse(stdout)
    parsed if parsed.is_a?(Hash) && parsed["selected"].is_a?(Array) && parsed["error"].blank?
  rescue Timeout::Error, Errno::ENOENT, JSON::ParserError
    nil
  end

  # Deterministic Ruby fallback mirroring Go's canonical-module dedup, Test* Jaccard > 0.70
  # clone dedup, and greedy IDF + harmonic diminishing-returns diversity selection.
  def analyze_in_ruby(payload)
    producer_module = payload.fetch("producer_module")
    target_set = payload.fetch("target_symbols", []).to_set
    limit = payload.fetch("limit", DEFAULT_LIMIT).to_i

    analyzed = payload.fetch("candidates", []).filter_map do |cand|
      manifest = GoManifest.parse(cand["go_mod"].to_s)
      next unless manifest && manifest.name.present?
      next if producer_module_copy?(manifest.name, producer_module)

      extracted = extract_ruby_usage(producer_module, cand["files"] || {})
      next if extracted[:symbols].empty?

      {
        "repository" => cand["repository"],
        "canonical_module" => manifest.name,
        "version" => cand["version"],
        "stars" => cand["stars"].to_i,
        "dependents" => cand["dependents"].to_i,
        "scorecard" => cand["scorecard"].to_f,
        "requires" => cand["go_mod"].to_s.scan(/^\s*(?:require\s+)?[a-z0-9.-]+\.[a-z0-9-]+\S+\s+v\d/i).size,
        "linked_tests" => extracted[:linked_tests],
        "test_names" => extracted[:test_names],
        "symbols" => extracted[:symbols],
        "vanity_source" => cand["vanity_source"],
        "discovery_source" => "automatic"
      }
    end

    kept = deduplicate_ruby(analyzed)
    selected = select_diverse_ruby(kept, limit, target_set)
    { "selected" => selected }
  end

  def extract_ruby_usage(producer_module, files)
    symbols = Set.new
    test_names = Set.new
    linked_tests = 0

    files.each do |filename, content|
      text = content.to_s
      aliases = {}
      text.scan(/^\s*(?:import\s+)?(?:([A-Za-z_][A-Za-z0-9_]*)\s+)?"(#{Regexp.escape(producer_module)}(?:\/[^"]*)?)"/) do |alias_name, import_path|
        pkg_alias = alias_name.presence || import_path.split("/").last
        aliases[pkg_alias] = import_path
      end

      file_symbols = Set.new
      aliases.each do |pkg_alias, import_path|
        text.scan(/\b#{Regexp.escape(pkg_alias)}\.([A-Z][A-Za-z0-9_]*)\b/) do |match|
          file_symbols << "#{import_path}.#{match.first}"
        end
      end
      symbols.merge(file_symbols)

      if filename.end_with?("_test.go")
        tests = text.scan(/^func\s+(Test[A-Za-z0-9_]+)\s*\(/).flatten
        test_names.merge(tests)
        linked_tests += tests.size if file_symbols.any?
      end
    end

    { symbols: symbols.to_a.sort, test_names: test_names.to_a.sort, linked_tests: }
  end

  def deduplicate_ruby(candidates)
    ordered = candidates.sort_by do |cand|
      [
        canonical_owner?(cand["repository"], cand["canonical_module"]) ? 0 : 1,
        -cand["stars"].to_i,
        -cand["test_names"].size,
        cand["repository"].to_s.downcase
      ]
    end

    seen_repos = Set.new
    seen_modules = Set.new
    seen_suites = []
    kept = []

    ordered.each do |cand|
      repo_key = cand["repository"].to_s.downcase
      mod_key = cand["canonical_module"].to_s.downcase
      next unless seen_repos.add?(repo_key)
      next if mod_key.present? && !seen_modules.add?(mod_key)

      tests = cand["test_names"].to_set
      if tests.size >= CLONE_MIN_TESTS && seen_suites.any? { |prev| prev.size >= CLONE_MIN_TESTS && jaccard(tests, prev) > CLONE_JACCARD_THRESHOLD }
        next
      end

      seen_suites << tests
      kept << cand
    end

    kept
  end

  def select_diverse_ruby(candidates, limit, target_set)
    doc_freq = Hash.new(0)
    candidates.each { |c| c["symbols"].uniq.each { |s| doc_freq[s] += 1 } }
    n_docs = [ candidates.size, 1 ].max
    seen_syms = Hash.new(0)
    remaining = candidates.dup
    selected = []

    while remaining.any? && selected.size < limit
      best_idx = nil
      best_score = -1.0
      best_new = 0

      remaining.each_with_index do |cand, idx|
        sym_gain = 0.0
        new_cnt = 0
        cand["symbols"].uniq.each do |sym|
          cnt = seen_syms[sym]
          new_cnt += 1 if cnt.zero?
          idf = 1.0 + Math.log2(1.0 + n_docs.to_f / (1.0 + doc_freq[sym]))
          weight = target_set.include?(sym) ? idf * 4.0 : idf
          sym_gain += weight / ((1.0 + cnt)**DIMINISHING_ALPHA)
        end

        pop_mult = 1.0 + 0.15 * Math.log2(1.0 + [ cand["stars"].to_i, 0 ].max) + 0.08 * Math.log2(1.0 + [ cand["dependents"].to_i, 0 ].max)
        pop_mult *= 1.0 + 0.03 * [ cand["scorecard"].to_f, 10.0 ].min if cand["scorecard"].to_f.positive?
        test_bonus = 1.0 + 0.10 * Math.log2(1.0 + [ cand["linked_tests"].to_i, 0 ].max)
        cost_mult = 1.0 / (1.0 + [ cand["requires"].to_i - 50, 0 ].max / 100.0)
        score = (sym_gain + 0.25) * pop_mult * test_bonus * cost_mult

        if best_idx.nil? || score > best_score || (score == best_score && cand["stars"].to_i > remaining[best_idx]["stars"].to_i)
          best_idx = idx
          best_score = score
          best_new = new_cnt
        end
      end

      chosen = remaining.delete_at(best_idx).dup
      chosen["symbols"].uniq.each { |sym| seen_syms[sym] += 1 }
      chosen["diversity_score"] = best_score.round(4)
      chosen["new_symbols"] = best_new
      chosen["admission_rank"] = selected.size + 1
      chosen["reasons"] = build_reasons(chosen)
      selected << chosen
    end

    selected
  end

  def build_reasons(cand)
    reasons = []
    if cand["new_symbols"].to_i.positive?
      reasons << "Covers #{cand["new_symbols"]} new exported symbol(s) (#{cand["symbols"].size} total)"
    elsif cand["symbols"].any?
      reasons << "References #{cand["symbols"].size} exported symbol(s)"
    end
    reasons << "#{cand["linked_tests"]} test(s) statically reach module APIs" if cand["linked_tests"].to_i.positive?
    reasons << "#{cand["stars"]} GitHub stars" if cand["stars"].to_i.positive?
    reasons << format("OpenSSF Scorecard %.1f/10 via deps.dev", cand["scorecard"].to_f) if cand["scorecard"].to_f.positive?
    reasons << "#{cand["dependents"]} dependents" if cand["dependents"].to_i.positive?
    reasons
  end

  def persist_suggestions!(selected)
    now = Time.current
    @library.with_lock do
      existing = @library.public_consumer_suggestions.index_by { it.repository_full_name.downcase }
      kept_keys = Set.new

      selected.each_with_index do |item, index|
        repo = item["repository"].to_s.strip
        next if repo.blank?

        key = repo.downcase
        kept_keys << key
        record = existing[key] || @library.public_consumer_suggestions.build(repository_full_name: repo)
        record.assign_attributes(
          repository_full_name: repo,
          canonical_module: item["canonical_module"].presence || "github.com/#{key}",
          module_version: item["version"].presence,
          discovery_source: item["discovery_source"].presence || "automatic",
          vanity_source: item["vanity_source"].presence,
          stars: item["stars"].to_i,
          dependents_count: item["dependents"].to_i,
          requires_count: item["requires"].to_i,
          linked_tests_count: item["linked_tests"].to_i,
          admission_rank: item["admission_rank"].to_i.positive? ? item["admission_rank"].to_i : index + 1,
          diversity_score: item["diversity_score"].to_f,
          new_symbols_count: item["new_symbols"].to_i,
          symbols: Array(item["symbols"]).first(50),
          reasons: Array(item["reasons"]).first(5),
          discovered_at: now
        )
        record.save!
      end

      @library.public_consumer_suggestions.automatic.where(dismissed_at: nil).find_each do |stale|
        stale.destroy! unless kept_keys.include?(stale.repository_full_name.downcase)
      end

      @library.update!(public_discovery_refreshed_at: now)
    end

    @library.public_consumer_suggestions.active.to_a
  end

  def producer_module_copy?(candidate_module, producer_module)
    c = candidate_module.to_s.downcase.strip
    p = producer_module.to_s.downcase.strip
    c == p || c.start_with?("#{p}/")
  end

  def canonical_owner?(repo, mod)
    r = repo.to_s.downcase
    m = mod.to_s.downcase
    m == "github.com/#{r}" || m.start_with?("github.com/#{r}/")
  end

  def jaccard(a, b)
    union = (a | b).size
    union.zero? ? 0.0 : (a & b).size.to_f / union
  end
end
