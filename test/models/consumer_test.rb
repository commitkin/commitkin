require "test_helper"

class ConsumerTest < ActiveSupport::TestCase
  test "Go verification accepts package and test selection and rejects driver overrides" do
    library = build(:library, ecosystem: "go", name: "example.org/prices/v2", manifest_path: "go.mod")
    consumer = build(:consumer, library:, repository: library.repository, command: "go test ./... -tags smoke -race -short -timeout=20s -run '^TestCost$'")
    assert_predicate consumer, :valid?
    %w[-exec=sh -count=0 -list=. -mod=vendor ../other].each do |arg|
      consumer.command = "go test #{arg}"
      assert_not consumer.valid?
      assert_includes consumer.errors[:command], I18n.t("errors.messages.invalid")
    end
  end

  test "PHP verification accepts PHPUnit selection and rejects scripts and report overrides" do
    library = build(:library, ecosystem: "php", name: "acme/prices", manifest_path: "composer.json")
    consumer = build(:consumer, library:, repository: library.repository)
    [ "vendor/bin/phpunit", "php ./vendor/bin/phpunit --filter=total --testsuite unit -c phpunit.xml tests/PricesTest.php" ].each do |command|
      consumer.command = command
      assert_predicate consumer, :valid?
    end
    [ "composer test", "vendor/bin/pest", "vendor/bin/phpunit --log-junit stale.xml", "vendor/bin/phpunit --filter", "vendor/bin/phpunit ../other" ].each do |command|
      consumer.command = command
      assert_not consumer.valid?, command
    end
  end

  setup do
    @producer = repositories(:one)
    @library = create(:library, repository: @producer)
  end

  test "an internal consumer is authorized only within its library's installation" do
    internal = create(:consumer, library: @library)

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
    consumer = build(:consumer, library: @library)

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
