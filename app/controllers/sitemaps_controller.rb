class SitemapsController < ApplicationController
  allow_unauthenticated_access

  def show
    expires_in 1.hour, public: true
    marketing = "https://#{PublicHosts::MARKETING}"
    app = "https://#{PublicHosts::APP}"
    @urls = [
      "#{marketing}/",
      "#{marketing}#{why_path}",
      "#{marketing}#{findings_path}",
      "#{marketing}#{cobra_boa_path}",
      *FindingCatalog.new.cases.map { "#{marketing}#{finding_path(it[:id])}" },
      "#{marketing}#{mcp_guide_path}",
      "#{marketing}#{privacy_path}",
      "#{marketing}#{terms_path}",
      "#{app}#{cli_path}"
    ]
    render formats: :xml, layout: false
  end
end
