require "test_helper"

class ConsumerTest < ActiveSupport::TestCase
  setup do
    @producer = repositories(:one)
    @library = create(:library, repository: @producer)
  end

  test "an internal consumer is authorized only within its library's installation" do
    internal = create(:consumer, library: @library, repository: create(:repository, github_installation: @producer.github_installation))

    assert internal.authorized?
    assert_includes Consumer.authorized, internal
  end

  test "an enrolled consumer is authorized only while its enrollment is active" do
    enrollment = create(:enrollment, producer: @producer, app: create(:repository))
    consumer = create(:consumer, library: @library, repository: enrollment.app, enrollment:)
    assert consumer.authorized?
    assert_includes Consumer.authorized, consumer

    enrollment.app.update!(archived: true)
    assert_not consumer.reload.authorized?
    assert_not_includes Consumer.authorized, consumer
  end

  test "a test command must start with a supported runner and cannot be a dry run" do
    consumer = build(:consumer, library: @library, repository: create(:repository, github_installation: @producer.github_installation), configuration_key: SecureRandom.uuid, state: "verifying")

    [ "bundle exec rspec spec/billing", "bin/rails test test/models", "bundle exec rake test", "bundle exec rails test" ].each do |command|
      consumer.command = command
      assert consumer.valid?, command
    end
    [ "rspec", "bundle exec rspec --dry-run", "bundle exec rspec 'unbalanced", "make test" ].each do |command|
      consumer.command = command
      assert_not consumer.valid?, command
      assert consumer.errors.added?(:command, :invalid)
    end
  end
end
