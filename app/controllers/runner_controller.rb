class RunnerController < ActionController::API
  def workflow
    path = Rails.root.join("runner/assets/workflow.yml")
    body = path.read.gsub("COMMITKIN_ORIGIN", Rails.configuration.x.compatibility_origin)
    body = body.gsub("BINARY_DIGEST", RunnerRelease.digests.fetch("linux-amd64"))
    send_data body, filename: Execution::WORKFLOW, type: "text/yaml", disposition: "attachment"
  end

  before_action :authenticate_execution, except: :workflow

  def heartbeat
    head :no_content
  end

  def inputs
    response.headers["Cache-Control"] = "no-store"
    render json: @execution.inputs
  end

  def result
    return head :payload_too_large if request.raw_post.bytesize > 32.kilobytes
    report = params.expect(report: {}).to_h.slice("base", "candidate", "seconds")
    @execution.report!(report)
    head :no_content
  end

  private

  def authenticate_execution
    token = request.authorization.to_s.delete_prefix("Bearer ")
    claims = GitHubActionsIdentity.verify(token)
    # The workflow can start while its dispatch is still recording GitHub's run ID.
    @execution = Execution.lock.find(params[:id])
    repo = @execution.consumer&.repository
    head :forbidden unless @execution.available? && repo && @execution.workflow_run_id &&
      claims["repository_id"] == repo.github_id.to_s && claims["run_id"] == @execution.workflow_run_id.to_s &&
      claims["event_name"] == "workflow_dispatch" && claims["run_attempt"] == "1" &&
      claims["workflow_sha"] == @execution.consumer_sha &&
      claims["workflow_ref"] == "#{repo.full_name}/.github/workflows/#{Execution::WORKFLOW}@refs/heads/#{repo.default_branch}"
  rescue JWT::DecodeError
    head :unauthorized
  end
end
