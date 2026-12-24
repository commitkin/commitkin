class FindingCatalog
  PAGE_SIZE = 10

  attr_reader :cases, :investigations

  def initialize
    @cases = I18n.t!("findings.cases")
    @investigations = I18n.t!("findings.investigations")
  end

  def groups
    @cases.group_by { it[:language] }.transform_values do |findings|
      findings.group_by { it[:package] }
    end
  end

  def related(finding)
    others = @cases.select { it[:language] == finding[:language] && it != finding }
    same_package, other_packages = others.partition { it[:package] == finding[:package] }
    (same_package + other_packages).first(2)
  end

  def find(id)
    @cases.find { it[:id] == id }
  end

  def investigation(finding)
    @investigations[finding[:id].to_sym]
  end

  def search(query: "", package: "", downstream: "", language: "", outcome: nil, page: 1)
    terms = query.downcase.split.uniq
    exact_names = [ package.downcase, query.downcase ]
    matches = @cases.select do |finding|
      finding[:package].downcase.include?(package.downcase) &&
        finding[:downstream].downcase.include?(downstream.downcase) &&
        (language.empty? || finding[:language].casecmp?(language)) &&
        (!outcome || outcome == status(finding)) &&
        matches_terms?(finding, terms)
    end
    matches.sort_by! do |finding|
      name = finding[:package].downcase
      [ exact_names.include?(name) ? 0 : 1,
        -terms.count { |term| name.include?(term) || finding[:headline].downcase.include?(term) }, finding[:id] ]
    end
    results = matches.slice((page - 1) * PAGE_SIZE, PAGE_SIZE).to_a.map { summary(it) }
    { total: matches.size, page:, next_page: (page + 1 if matches.size > page * PAGE_SIZE), results: }
  end

  def details(id:)
    finding = find(id) or raise ActiveRecord::RecordNotFound
    result = summary(finding).merge(finding.slice(:change, :observations, :excerpt, :revisions, :environment, :test, :scope, :fix, :links))
    if (record = investigation(finding))
      result[:investigation] = record.slice(:side, :impact, :diagnosis, :result, :sources, :pr, :check_id)
        .merge(url: "#{result[:url]}#investigation")
    end
    result
  end

  private

  def matches_terms?(finding, terms)
    return true if terms.empty?

    text = [
      *finding.values_at(:id, :package, :downstream, :headline, :impact, :change, :excerpt, :fix),
      investigation(finding)&.dig(:diagnosis)
    ].join(" ").downcase
    terms.all? { |term| text.include?(term) }
  end

  def status(finding)
    investigation(finding)&.fetch(:outcome) || "comparison_only"
  end

  def summary(finding)
    record = investigation(finding)
    label = I18n.t!("findings.investigation.#{record.fetch(:badge, record.fetch(:outcome))}") if record
    finding.slice(:id, :language, :package, :downstream, :headline, :impact).merge(
      url: "https://#{PublicHosts::MARKETING}/findings/#{finding[:id]}", outcome: status(finding), qualification: label
    ).compact
  end
end
