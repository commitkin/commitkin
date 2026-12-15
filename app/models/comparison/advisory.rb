# What the opted-in consumers' check may disclose. Private apps appear only as counts by outcome.
# A public app is named only while GitHub still reports it as public under its consenting owner.
class Comparison::Advisory
  PublicResult = Data.define(:repository, :execution)

  def initialize(comparison, fresh: false)
    @comparison = comparison
    @fresh = fresh
  end

  def notice
    if @comparison.superseded? then :cancelled
    elsif @comparison.conflict? then :conflict
    elsif @comparison.fork? && !@comparison.fork_approved_at? then :approval
    end
  end

  def executions
    @comparison.executions.advisory.includes(consumer: [ :enrollment, { library: :repository, repository: { github_installation: :account } } ])
  end

  def public_results
    disclosed.first
  end

  def private_counts
    disclosed.last
  end

  private

  def disclosed
    @disclosed ||= begin
      public, counts = [], Hash.new(0)
      executions.order(:created_at).each do |execution|
        consumer = execution.consumer
        next unless consumer&.authorized?

        if consumer.enrollment.consented_private?
          counts[execution.status] += 1
        elsif consumer.repository.github_visibility_matches?(fresh: @fresh)
          public << PublicResult.new(consumer.repository, execution)
        end
      end
      [ public, counts ]
    end
  end
end
