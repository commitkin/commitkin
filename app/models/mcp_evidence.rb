class McpEvidence
  PAGE_SIZE = 20
  EXCERPT_LIMIT = 2048

  class InvalidSelector < StandardError; end

  def initialize(user)
    @user = user
  end

  def consumers(producer:, consumer: nil, page: 1)
    visible = @user.access(fresh: true).repositories
    library = Library.eager_load(:repository).find_by!(repository: visible.with_full_name(producer))
    data = library.cli_discovery(visible, consumer_name: consumer, include_gaps: true, fresh: true)
    targets = data[:consumers].map { it.merge(state: "verified") } + data[:gaps].map { it.merge(state: "gap") }
    data.except(:consumers, :gaps).merge(tests_run: false, **paginate(targets, page))
  end

  def pull_request(url: nil, producer: nil, number: nil, page: 1)
    if url && !producer && !number
      match = %r{\Ahttps://github\.com/([a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+)/pull/([1-9]\d{0,9})/?\z}.match(url)
      raise InvalidSelector unless match

      producer, number = match.captures
    elsif url || !producer || !number
      raise InvalidSelector
    end
    investigation(producer:, number:).summary_page(page:, per_page: PAGE_SIZE)
  end

  def run(run:, page: 1)
    investigation(run:).summary_page(page:, per_page: PAGE_SIZE)
  end

  def failure(run:, execution:)
    entry = investigation(run:).diagnostic_entry(execution)

    result = entry.slice(:execution, :verdict, :reason, :missing).merge(run:, truncated: false)
    entry.slice(:base, :candidate, :setup).each do |key, text|
      result[:truncated] = true if text.length > EXCERPT_LIMIT
      result[key] = text.first(EXCERPT_LIMIT) if text.present?
    end
    result
  end

  private

  def investigation(**selector)
    Comparison::Investigation.lookup(@user.access(fresh: true).repositories, **selector)
  end

  def paginate(entries, page)
    { total: entries.size, page:, next_page: (page + 1 if entries.size > page * PAGE_SIZE), results: entries.slice((page - 1) * PAGE_SIZE, PAGE_SIZE).to_a }
  end
end
