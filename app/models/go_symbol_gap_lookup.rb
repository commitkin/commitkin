require "digest"

# Lazy on-demand 0-hit symbol gap lookup for public Go libraries.
# When a PR modifies exported Go symbols that 0 enrolled/discovered consumers reference,
# this performs bounded, cached, rate-limit-safe GitHub code searches to suggest 1-3
# public Go repositories calling those exact symbols. Suggestions are static signals only.
class GoSymbolGapLookup
  MAX_SYMBOLS = 3
  MAX_RESULTS = 3
  CACHE_TTL = 24.hours
  EXPORTED_IDENT = /\A[A-Z][A-Za-z0-9_]{0,60}\z/

  def initialize(library, cache: Rails.cache)
    @library = library
    @cache = cache
  end

  def lookup!(uncovered_symbols)
    return [] unless eligible?

    module_path = @library.name
    producer_owner = @library.repository.owner.downcase
    excluded = excluded_repositories
    by_repo = {}
    queried = 0
    seen_symbols = Set.new

    @library.repository.github_installation.with_rest_client do |api|
      Array(uncovered_symbols).each do |symbol|
        break if queried >= MAX_SYMBOLS

        sym = symbol.to_s.strip
        next if sym.blank? || !seen_symbols.add?(sym)

        subpkg, short_sym = split_symbol(module_path, sym)
        next unless subpkg && short_sym

        queried += 1
        hits, rate_limited = search_symbol(api, subpkg, short_sym, producer_owner)
        break if rate_limited

        hits.each do |hit|
          key = hit[:repository].downcase
          next if excluded.include?(key)

          entry = (by_repo[key] ||= { repository: hit[:repository], symbols: Set.new, pkg_dir: hit[:pkg_dir], has_test: false })
          entry[:symbols] << sym
          if hit[:is_test]
            entry[:has_test] = true
            entry[:pkg_dir] = hit[:pkg_dir]
          end
        end
      end

      return [] if by_repo.empty?

      ranked = by_repo.values.sort_by { |h| [ h[:has_test] ? 0 : 1, -h[:symbols].size, h[:repository].downcase ] }
      validated = []
      checked = 0

      ranked.each do |cand|
        break if validated.size >= MAX_RESULTS || checked >= MAX_RESULTS * 3

        checked += 1
        meta = fetch_public_repo_metadata(api, cand[:repository])
        next unless meta

        validated << cand.merge(repository: meta[:full_name], stars: meta[:stars])
      end

      persist_gap_suggestions!(validated)
    end
  end

  def eligible?
    @library.is_a?(Library::Go) && !@library.repository.private? && !@library.repository.archived? &&
      @library.repository.github_installation.active?
  end

  def split_symbol(producer_module, symbol)
    return nil unless symbol.start_with?(producer_module)

    rest = symbol.delete_prefix(producer_module)
    if rest.start_with?(".")
      subpkg = producer_module
      member = rest.delete_prefix(".")
    elsif rest.start_with?("/")
      dot = rest.index(".")
      return nil unless dot && dot > 1

      subpkg = producer_module + rest[0...dot]
      member = rest[(dot + 1)..]
    else
      return nil
    end

    short_sym = member.split(".").last
    return nil unless EXPORTED_IDENT.match?(short_sym.to_s)

    [ subpkg, short_sym ]
  end

  private

  def search_symbol(api, subpkg, short_sym, producer_owner)
    test_query = %("#{subpkg}" "#{short_sym}" language:Go path:*_test.go)
    hits, limited = cached_code_search(api, test_query, producer_owner)
    return [ hits, limited ] if limited || hits.any?

    broad_query = %("#{subpkg}" "#{short_sym}" language:Go)
    cached_code_search(api, broad_query, producer_owner)
  end

  def cached_code_search(api, query, producer_owner)
    cache_key = [ "go-symbol-gap", @library.name, Digest::SHA256.hexdigest(query)[0, 24] ]
    cached = @cache.read(cache_key)
    return [ cached, false ] unless cached.nil?

    result = api.search_code(query, per_page: 25)
    seen = Set.new
    hits = Array(result.items).filter_map do |item|
      repo = item.repository
      next unless repo && !repo.fork && !repo.private
      next if repo.full_name.blank? || repo.full_name.split("/", 2).first.downcase == producer_owner
      next if item.path.to_s.include?("vendor/")

      dir = File.dirname(item.path.to_s)
      pkg_dir = dir == "." ? "." : "./#{dir}"
      next unless seen.add?([ repo.full_name.downcase, pkg_dir ])

      { repository: repo.full_name, pkg_dir:, is_test: item.path.to_s.end_with?("_test.go") }
    end

    @cache.write(cache_key, hits, expires_in: CACHE_TTL)
    [ hits, false ]
  rescue *Octokit::RATE_LIMITED_ERRORS
    [ [], true ]
  rescue Octokit::Error, Faraday::Error
    [ [], false ]
  end

  def fetch_public_repo_metadata(api, repo_name)
    remote = GitHub::API.unless_denied { api.repository(repo_name) }
    return nil unless remote && !remote.private && !remote.archived && !remote.fork

    { full_name: remote.full_name.presence || repo_name, stars: remote.stargazers_count.to_i }
  rescue Octokit::Error, Faraday::Error
    nil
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
    @library.public_consumer_suggestions.where.not(dismissed_at: nil).pluck(:repository_full_name).each do |name|
      names << name.downcase
    end
    names
  end

  def persist_gap_suggestions!(validated)
    return [] if validated.empty?

    now = Time.current
    saved = []
    @library.with_lock do
      next_rank = (@library.public_consumer_suggestions.maximum(:admission_rank) || 0) + 1
      existing = @library.public_consumer_suggestions.index_by { it.repository_full_name.downcase }

      validated.sort_by { |v| [ -v[:symbols].size, -v[:stars], v[:repository].downcase ] }.each do |item|
        repo = item[:repository]
        matched = item[:symbols].to_a.sort
        reason = "References #{matched.size} uncovered exported symbol(s) (#{matched.join(", ")})"
        reason += " in Go test files" if item[:has_test]

        record = existing[repo.downcase] || @library.public_consumer_suggestions.build(
          repository_full_name: repo,
          canonical_module: "github.com/#{repo.downcase}",
          admission_rank: next_rank
        )
        next_rank += 1 if record.new_record?

        record.assign_attributes(
          discovery_source: record.persisted? && record.discovery_source == "automatic" ? "automatic" : "symbol_gap",
          stars: item[:stars],
          symbols: (Array(record.symbols) | matched).first(50),
          matched_gap_symbols: (Array(record.matched_gap_symbols) | matched).first(10),
          reasons: ([ reason ] + Array(record.reasons)).uniq.first(5),
          discovered_at: now
        )
        record.save!
        saved << record
      end
    end
    @library.broadcast_refresh_later if saved.any?
    saved
  end
end
