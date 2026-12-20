class AnalyticsCounter < ApplicationRecord
  REFERRERS = %w[github-outreach github search direct other].freeze
  PAGE_EVENTS = %w[
    homepage_viewed get_started_clicked homepage_cli_clicked homepage_example_clicked homepage_findings_clicked homepage_sign_in_clicked
    findings_index_viewed findings_index_detail_clicked findings_index_sign_in_clicked
    finding_viewed finding_check_clicked finding_connect_clicked finding_cli_clicked finding_sign_in_clicked
    cli_viewed cli_download_clicked cli_sign_in_clicked sign_in_started
  ].freeze

  # Isolate optional writes even inside a webhook or comparison transaction.
  def self.measure(&block)
    return unless Rails.configuration.x.analytics_enabled

    Rails.error.handle { transaction(requires_new: true, &block) }
  end

  def self.referrer_category(referer)
    return "direct" if referer.blank?

    case URI.parse(referer).host.to_s.downcase
    when /\A(?:.+\.)?github\.com\z/ then "github"
    when /\A(?:www\.)?(?:google\.[a-z.]+|bing\.com|duckduckgo\.com)\z/ then "search"
    else "other"
    end
  rescue URI::InvalidURIError
    "other"
  end

  def self.record!(metric, referrer_category: "")
    # A request spanning midnight can race the export of yesterday's bucket.
    # If it is already sealed, count the action in the current open day.
    loop do
      result = upsert({ day: Time.now.utc.to_date, metric:, referrer_category:, total: 1 },
        unique_by: %i[day metric referrer_category], returning: [ :id ],
        on_duplicate: Arel.sql("total = analytics_counters.total + 1 WHERE NOT analytics_counters.exported"))
      break if result.any?
    end
  end

  def self.export_closed_days
    client = PosthogClient.new(ingestion_host: ENV.fetch("POSTHOG_INGESTION_HOST"), project_token: Rails.configuration.x.posthog_project_token)
    where(day: ...Time.now.utc.to_date, exported: false).find_each do |counter|
      counter.export!(client)
    end
  end

  def export!(client)
    with_lock do
      return if exported? || day >= Time.now.utc.to_date

      properties = { count: total }
      properties[:referrer_category] = referrer_category if referrer_category.present?
      client.capture(id:, name: "daily_#{metric}", timestamp: day.to_time(:utc), properties:)
      update!(exported: true)
    end
  end
end

# == Schema Information
#
# Table name: analytics_counters
# Database name: primary
#
#  id                :uuid             not null, primary key
#  day               :date             not null
#  exported          :boolean          default(FALSE), not null
#  metric            :string           not null
#  referrer_category :string           default(""), not null
#  total             :bigint           not null
#
# Indexes
#
#  idx_on_day_metric_referrer_category_347c023986  (day,metric,referrer_category) UNIQUE
#
