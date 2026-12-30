module SetupRecipeBundleListing
  extend ActiveSupport::Concern

  def index
    raw_ecosystem = params.expect(:ecosystem) if params[:ecosystem].present?
    package = params.expect(:package) if params[:package].present?

    ecosystem = SetupRecipe.supported_ecosystem(raw_ecosystem) if raw_ecosystem
    if raw_ecosystem && !ecosystem
      return render json: { error: "Unsupported ecosystem" }, status: :unprocessable_content
    end

    scope = SetupRecipe.filter_verified(ecosystem:, package:)
    render json: SetupRecipe.export_bundle(scope.limit(SetupRecipe::MAX_BUNDLE_RECIPES))
  end
end
