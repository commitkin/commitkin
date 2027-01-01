class AnalyticsCounter < ApplicationRecord
  REFERRERS = %w[github-outreach github search direct other].freeze
  # https://www.google.com/supported_domains
  GOOGLE_DOMAINS = %w[
    com ad ae com.af com.ag al am co.ao com.ar as at com.au az ba com.bd be bf bg com.bh bi bj com.bn com.bo
    com.br bs bt co.bw by com.bz ca cd cf cg ch ci co.ck cl cm cn com.co co.cr com.cu cv com.cy cz de dj dk dm
    com.do dz com.ec ee com.eg es com.et fi com.fj fm fr ga ge gg com.gh com.gi gl gm gr com.gt gy com.hk hn hr
    ht hu co.id ie co.il im co.in iq is it je com.jm jo co.jp co.ke com.kh ki kg co.kr com.kw kz la com.lb li lk
    co.ls lt lu lv com.ly co.ma md me mg mk ml com.mm mn com.mt mu mv mw com.mx com.my co.mz com.na com.ng
    com.ni ne nl no com.np nr nu co.nz com.om com.pa com.pe com.pg com.ph com.pk pl pn com.pr ps pt com.py
    com.qa ro ru rw com.sa com.sb sc se com.sg sh si sk com.sl sn so sm sr st com.sv td tg co.th com.tj tl tm tn
    to com.tr tt com.tw co.tz com.ua co.ug co.uk com.uy co.uz com.vc co.ve co.vi com.vn vu ws rs co.za co.zm
    co.zw cat
  ].map { |suffix| "google.#{suffix}" }.to_set.freeze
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

    case referral_domain(referer)
    when "github.com" then "github"
    when nil then "other"
    else "search"
    end
  end

  def self.referral_domain(referer)
    return if referer.blank?

    host = URI.parse(referer).host.to_s.downcase.delete_prefix("www.")
    case host
    when /\A(?:.+\.)?github\.com\z/ then "github.com"
    when GOOGLE_DOMAINS then "google.com"
    when "bing.com", "duckduckgo.com" then host
    end
  rescue URI::InvalidURIError
    nil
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
