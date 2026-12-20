class FindingsController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def index
    measure_page "findings_index"
    cases = t("findings.cases")
    @count = cases.size
    @investigations = t("findings.investigations")
    @groups = cases.group_by { it[:language] }.transform_values do |findings|
      findings.group_by { it[:package] }
    end
  end

  def show
    cases = t("findings.cases")
    @finding = cases.find { it[:id] == params[:id] }
    unless @finding
      return head :not_found unless request.format.html?

      self.response = ErrorsController.page(404)
      return
    end

    measure_page "finding"
    @investigation = t("findings.investigations.#{@finding[:id]}", default: nil)
    @patch = FindingPatch.new(Rails.root.join("config/findings/#{@finding[:id]}.patch").read) if @investigation

    if (harness = @investigation&.dig(:python_build, :harness))
      @harness = FindingPatch.new(Rails.root.join("config/findings", harness).read)
    end

    related = cases.select { it[:language] == @finding[:language] && it != @finding }
    same_package, others = related.partition { it[:package] == @finding[:package] }
    @related = (same_package + others).first(2)
  end
end
