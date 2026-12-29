class FindingsController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def index
    measure_page "findings_index"
    catalog = FindingCatalog.new
    @count = catalog.cases.size
    @investigations = catalog.investigations
    @groups = catalog.groups
  end

  def cobra_boa
    measure_page "finding"
  end

  def show
    catalog = FindingCatalog.new
    @finding = catalog.find(params.expect(:id))
    unless @finding
      return head :not_found unless request.format.html?

      self.response = ErrorsController.page(404)
      return
    end

    @investigation = catalog.investigation(@finding)
    @patch = FindingPatch.new(Rails.root.join("config/findings/#{@finding[:id]}.patch").read) if @investigation
    if params[:format] == "patch"
      return head :not_found unless @patch

      expires_in 1.hour, public: true
      return render plain: @patch.source
    end

    measure_page "finding"
    if (harness = @investigation&.dig(:python_build, :harness))
      @harness = FindingPatch.new(Rails.root.join("config/findings", harness).read)
    end

    @related = catalog.related(@finding)
  end
end
